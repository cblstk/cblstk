package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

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

func TestSettingsSection_ByRole(t *testing.T) {
	tests := []struct {
		name      string
		giveToken string
		giveRole  panel.Role
		want      bool
	}{
		{name: "admin", giveToken: goodToken, want: true},
		{name: "owner", giveToken: bobToken, giveRole: panel.RoleOwner, want: true},
		{name: "operator", giveToken: bobToken, giveRole: panel.RoleOperator, want: false},
		{name: "viewer", giveToken: bobToken, giveRole: panel.RoleViewer, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			p.servers[0].Role = tt.giveRole
			p.servers[0].Settings = panel.ServerSettings{SleepAfterMin: 15, BackupEveryH: 6, BackupKeep: 3}
			rec, _ := serveAs(tt.giveToken, p, http.MethodGet, "/servers/1", false)
			body := rec.Body.String()
			if got := strings.Contains(body, `data-testid="server-settings"`); got != tt.want {
				t.Fatalf("settings shown = %v, want %v", got, tt.want)
			}
			if tt.want {
				wantBody(t, body,
					`action="/servers/1/settings"`,
					`name="sleep_after_min" min="0" max="1440" value="15"`,
					`name="backup_every_h" min="0" max="168" value="6"`,
					`name="backup_keep" min="1" max="100" value="3"`,
				)
			}
		})
	}
}

func TestSettingsChanges(t *testing.T) {
	good := url.Values{"sleep_after_min": {"10"}, "backup_every_h": {"6"}, "backup_keep": {"3"}}
	bad := url.Values{"sleep_after_min": {"2000"}, "backup_every_h": {"six"}, "backup_keep": {"3"}}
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
			wantBody: []string{`data-testid="settings-notice">Saved.</p>`},
		},
		{
			name: "bad values", giveToken: goodToken, giveForm: bad,
			wantCode: http.StatusBadRequest, wantSettings: "[]",
			wantBody: []string{
				`data-testid="settings-problem">Sleep after must be`, `data-testid="settings-problem">Back up every must be`,
				`name="sleep_after_min" min="0" max="1440" value="2000"`, `name="backup_every_h" min="0" max="168" value="six"`,
			},
		},
		{
			name: "not an owner", giveToken: bobToken, giveRole: panel.RoleOperator, giveForm: good,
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
			if page := strings.Contains(body, `data-testid="server-settings"`); page != (len(tt.wantBody) > 0) {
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
		{name: "GET", method: "GET", path: "/servers/1/settings", token: goodToken, wantCode: http.StatusMethodNotAllowed},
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
