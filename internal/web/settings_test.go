package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) SetSettings(ctx context.Context, by panel.Actor, id int64, st panel.ServerSettings) error {
	if _, err := f.Server(ctx, by, id); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings = append(f.settings, st)
	return f.settingsErr
}

// TestSettingsForms checks that each form shows what is stored, with its bounds.
func TestSettingsForms(t *testing.T) {
	p := demoPanel()
	p.servers[0].Settings = panel.ServerSettings{SleepAfterMin: 15, BackupEveryH: 6, BackupKeep: 3}
	for path, want := range map[string][]string{
		"/servers/1/settings": {`name="sleep_after_min" min="0" max="1440" value="15"`},
		"/servers/1/backups":  {`name="backup_every_h" min="0" max="168" value="6"`, `name="backup_keep" min="1" max="100" value="3"`},
	} {
		rec, _ := serve(p, http.MethodGet, path, false)
		wantBody(t, rec.Body.String(), append(want, `action="/servers/1/settings"`)...)
	}
}

func TestSettingsChanges(t *testing.T) {
	good := url.Values{"sleep_after_min": {"10"}, "backup_every_h": {"6"}, "backup_keep": {"3"}}
	bad := url.Values{"backup_every_h": {"six"}, "backup_keep": {"1000"}}
	tests := []struct {
		name         string
		giveToken    string
		giveRole     panel.Role
		giveForm     url.Values
		giveErr      error
		wantCode     int
		wantSettings string   // what the panel was asked to store
		wantBody     []string // nothing for a bare answer, without the page
	}{
		{
			name: "saved", giveToken: bobToken, giveRole: panel.RoleOwner, giveForm: good,
			wantCode: http.StatusOK, wantSettings: "[sleep after 10 min, back up every 6 h, keep 3]",
			wantBody: []string{`data-testid="sleep-notice">Saved.</p>`},
		},
		{
			name: "bad values", giveToken: goodToken, giveForm: bad,
			wantCode: http.StatusBadRequest, wantSettings: "[]",
			wantBody: []string{
				`data-testid="schedule-problem">Back up every must be`, `data-testid="schedule-problem">Keep must be`,
				`name="backup_every_h" min="0" max="168" value="six"`, `name="backup_keep" min="1" max="100" value="1000"`,
			},
		},
		{
			name: "not an owner", giveToken: bobToken, giveRole: panel.RoleOperator, giveForm: good,
			wantCode: http.StatusForbidden, wantSettings: "[]",
		},
		{
			name: "no owner any more", giveToken: bobToken, giveRole: panel.RoleOwner, giveForm: good,
			giveErr: fmt.Errorf("server 1: %w", panel.ErrForbidden), wantCode: http.StatusForbidden, wantSettings: "[sleep after 10 min, back up every 6 h, keep 3]",
		},
		{
			name: "bad values from an operator", giveToken: bobToken, giveRole: panel.RoleOperator, giveForm: bad,
			wantCode: http.StatusForbidden, wantSettings: "[]",
		},
		{
			name: "bad values from a stranger", giveToken: carolToken, giveForm: bad,
			wantCode: http.StatusNotFound, wantSettings: "[]",
		},
		{
			name: "panel failure", giveToken: goodToken, giveForm: good, giveErr: errors.New("database on fire"),
			wantCode: http.StatusInternalServerError, wantSettings: "[sleep after 10 min, back up every 6 h, keep 3]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.servers[0].Role = tt.giveRole
			if tt.giveToken == carolToken {
				p.servers = p.servers[1:] // carol has no role on server 1
			}
			p.settingsErr = tt.giveErr
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
			rec, logs := request(h, http.MethodPost, "/servers/1/settings", tt.giveToken, tt.giveForm, nil)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			if got := fmt.Sprint(p.settings); got != tt.wantSettings {
				t.Errorf("panel asked to store %s, want %s", got, tt.wantSettings)
			}
			body := rec.Body.String()
			if page := strings.Contains(body, "<html"); page != (len(tt.wantBody) > 0) {
				t.Errorf("settings shown = %v, want %v", page, len(tt.wantBody) > 0)
			}
			wantBody(t, body, tt.wantBody...)
			if strings.Contains(body, "fire") || (tt.wantCode == http.StatusInternalServerError) != strings.Contains(logs, "fire") {
				t.Errorf("body %q, logs %q; want the cause in the log only", body, logs)
			}
		})
	}
}

func TestSettingsChanges_Refused(t *testing.T) {
	good := url.Values{"sleep_after_min": {"10"}, "backup_every_h": {"6"}, "backup_keep": {"3"}}
	for _, tt := range []struct {
		name, method, path, token string
		form                      url.Values
		wantCode                  int
	}{
		{name: "bad id", method: "POST", path: "/servers/x/settings", token: goodToken, form: good, wantCode: http.StatusNotFound},
		{name: "no session", method: "POST", path: "/servers/1/settings", form: good, wantCode: http.StatusSeeOther},
		{name: "oversized form", method: "POST", path: "/servers/1/settings", token: goodToken, form: url.Values{"backup_keep": {strings.Repeat("1", maxForm)}}, wantCode: http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) }
			rec, _ := request(h, tt.method, tt.path, tt.token, tt.form, nil)
			if rec.Code != tt.wantCode || len(p.settings) != 0 {
				t.Errorf("status %d, settings %v; want %d and none", rec.Code, p.settings, tt.wantCode)
			}
		})
	}
}

// boxes are the titles of the boxes in body.
func boxes(t *testing.T, body io.Reader) []string {
	t.Helper()
	var titles []string
	for _, box := range find(parse(t, body), func(n *html.Node) bool { return hasClass(n, "box") }) {
		titles = append(titles, spoken(find(box, func(n *html.Node) bool { return n.Data == "h2" })[0]))
	}
	return titles
}

// TestSettingsBoxes checks that each part of the settings has a box for each thing that
// is changed on its own.
func TestSettingsBoxes(t *testing.T) {
	ownJar := func(p *fakePanel) { p.servers[0].Software = loaders.Pinned{} }
	for _, tt := range []struct {
		name, token, path string
		change            func(*fakePanel)
		want              []string
	}{
		{name: "game", token: bobToken, path: "properties", want: []string{"Game"}},
		{name: "server, as owner", token: bobToken, path: "settings", want: []string{"Name", "Sleep", "Software"}},
		{name: "server, as admin", token: goodToken, path: "settings", want: []string{"Name", "Sleep", "Software", "Machine"}},
		{name: "a jar of its own", token: goodToken, path: "settings", change: ownJar, want: []string{"Name", "Sleep", "Machine"}},
		{name: "access", token: bobToken, path: "access", want: []string{"Access", "Give a role"}},
		{name: "delete", token: goodToken, path: "delete", want: []string{"Delete"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			if tt.change != nil {
				tt.change(p)
			}
			rec, _ := serveAs(tt.token, p, http.MethodGet, "/servers/1/"+tt.path, false)
			if got := boxes(t, rec.Body); !slices.Equal(got, tt.want) {
				t.Errorf("boxes %q, want %q", got, tt.want)
			}
		})
	}
	rec, _ := serve(fabricPanel(""), http.MethodGet, "/servers/1/settings", false)
	wantBody(t, rec.Body.String(), `data-testid="software">Fabric 26.3 (build 0.19.5+1.1.1)</p>`)
}

// TestSettingsBoxes_SayWhatTheyDid checks that what a change did, or why it was refused,
// is said once and in the box that has its form.
func TestSettingsBoxes_SayWhatTheyDid(t *testing.T) {
	refusal := &panel.ProblemsError{What: panel.ErrInvalidServer, Problems: []string{"no"}}
	for _, tt := range []struct {
		path string
		form url.Values
		box  string
	}{
		{"edit", url.Values{"name": {"x"}}, "Name"},
		{"edit", url.Values{"version": {"26.4"}}, "Software"},
		{"edit", url.Values{"memory": {"4096"}, "port": {"25570"}, "java": {"java"}, "java_args": {""}}, "Machine"},
		{"settings", url.Values{"sleep_after_min": {"6"}}, "Sleep"},
		{"access/grant", url.Values{"username": {"dave"}, "role": {"viewer"}}, "Give a role"},
		{"access/revoke", url.Values{"username": {"dave"}}, "Access"},
	} {
		for _, refused := range []bool{false, true} {
			p, a := fabricPanel(""), &fakeAccounts{}
			p.servers[0].Settings.BackupKeep = 1
			if refused {
				p.editErr, a.roleErr = refusal, panel.ErrUserNotFound
				if tt.path == "settings" {
					tt.form = url.Values{"sleep_after_min": {"x"}}
				}
			}
			h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, a, log) }
			rec, _ := request(h, http.MethodPost, "/servers/1/"+tt.path, goodToken, tt.form, nil)
			role := map[bool]string{false: "status", true: "alert"}[refused]
			said := func(n *html.Node) bool { return attr(n, "role") == role && !hasClass(n, "console-status") }
			var got []string
			for _, box := range find(parse(t, rec.Body), func(n *html.Node) bool { return hasClass(n, "box") }) {
				for range find(box, said) {
					got = append(got, spoken(find(box, func(n *html.Node) bool { return n.Data == "h2" })[0]))
				}
			}
			if !slices.Equal(got, []string{tt.box}) {
				t.Errorf("%s %v, refused %t: status %d, said in %q; want %q", tt.path, tt.form, refused, rec.Code, got, tt.box)
			}
		}
	}
}

// TestGrant_Refused checks that a role that could not be given comes back as typed.
func TestGrant_Refused(t *testing.T) {
	a := &fakeAccounts{roleErr: panel.ErrUserNotFound}
	form := url.Values{"username": {"dvae"}, "role": {"operator"}}
	rec, _ := request(accessHandler("", a), http.MethodPost, "/servers/1/access/grant", goodToken, form, nil)
	wantBody(t, rec.Body.String(), `name="username" value="dvae"`, `<option value="operator" selected>operator</option>`)
	a.roleErr = nil
	rec, _ = request(accessHandler("", a), http.MethodPost, "/servers/1/access/grant", goodToken, form, nil)
	wantBody(t, rec.Body.String(), `name="username" value=""`, `<option value="operator">operator</option>`)
}
