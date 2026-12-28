package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) Delete(ctx context.Context, by panel.Actor, id int64, confirm string) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	f.deleted = append(f.deleted, fmt.Sprintf("%d %s", id, confirm))
	return f.deleteErr
}

func TestDeleteSection_ByRole(t *testing.T) {
	for _, tt := range []struct {
		name  string
		token string
		role  panel.Role
		want  bool
	}{
		{name: "admin", token: goodToken, want: true},
		{name: "owner", token: bobToken, role: panel.RoleOwner},
		{name: "operator", token: bobToken, role: panel.RoleOperator},
		{name: "viewer", token: bobToken, role: panel.RoleViewer},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := serveAs(tt.token, fabricPanel(tt.role), http.MethodGet, "/servers/1", false)
			if got := strings.Contains(rec.Body.String(), `action="/servers/1/delete"`); got != tt.want {
				t.Errorf("delete form shown: %v, want %v", got, tt.want)
			}
		})
	}
}

// Off-site copies outlive their server, so nobody may be told that all is gone.
func TestDeleteSection_SaysWhatStays(t *testing.T) {
	rec, _ := serve(fabricPanel(""), http.MethodGet, "/servers/1", false)
	wantBody(t, rec.Body.String(), "all its backups on this machine", "Off-site copies of them stay", `<a href="/admin/offsite/older">Older copies</a>`)
}

func TestDeleteServer(t *testing.T) {
	p := fabricPanel("")
	rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/delete", goodToken, url.Values{"confirm": {"demo"}}, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Errorf("status %d to %q, want the server list", rec.Code, rec.Header().Get("Location"))
	}
	if got := fmt.Sprint(p.deleted); got != "[1 demo]" {
		t.Errorf("deleted %s, want server 1, confirmed as typed", got)
	}
}

func TestDeleteServer_Refused(t *testing.T) {
	tests := []struct {
		name     string
		path     string // default /servers/1/delete
		err      error
		wantCode int
		want     []string // nothing for a bare answer
	}{
		{name: "wrong name", err: panel.ErrNotConfirmed, wantCode: http.StatusBadRequest, want: []string{`data-testid="delete-error">Type the server&#39;s name to delete it.`}},
		{name: "running", err: panel.ErrNotStopped, wantCode: http.StatusConflict, want: []string{"Stop the server first."}},
		{name: "busy", err: nodeapi.ErrBusy, wantCode: http.StatusConflict, want: []string{"busy"}},
		{name: "shared directory", err: panel.ErrDirTaken, wantCode: http.StatusConflict, want: []string{"directory already taken"}},
		{name: "node failure", err: errors.New("disk on fire"), wantCode: http.StatusInternalServerError, want: []string{"Not everything could be deleted"}},
		{name: "forbidden", err: panel.ErrForbidden, wantCode: http.StatusForbidden},
		{name: "no such server", path: "/servers/9/delete", wantCode: http.StatusNotFound},
		{name: "not an id", path: "/servers/x/delete", wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel("")
			p.deleteErr = tt.err
			path := "/servers/1/delete"
			if tt.path != "" {
				path = tt.path
			}
			rec, logs := request(panelHandler(p), http.MethodPost, path, goodToken, url.Values{"confirm": {"x"}}, nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode || strings.Contains(body, "<html") != (len(tt.want) > 0) || strings.Contains(body, "fire") {
				t.Errorf("status %d, body %q; want %d", rec.Code, body, tt.wantCode)
			}
			wantBody(t, body, tt.want...)
			if tt.name == "node failure" && !strings.Contains(logs, "fire") {
				t.Errorf("logs = %q, want the cause", logs)
			}
		})
	}
}
