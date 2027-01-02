package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// forgejo and codeberg are the login providers that the fake accounts have.
var (
	forgejo  = panel.LoginProvider{ID: 1, Name: "<b>Forgejo</b>", Issuer: "https://git.example", ClientID: "client-1", MakesAccounts: true, Links: 1}
	codeberg = panel.LoginProvider{ID: 4, Name: "Codeberg", Issuer: "https://codeberg.org", ClientID: "client-4"}
)

func (f *fakeAccounts) LoginProviders(_ context.Context, by panel.Actor) ([]panel.LoginProvider, int64, error) {
	if !by.Admin {
		return nil, 0, panel.ErrForbidden
	}
	return []panel.LoginProvider{codeberg, forgejo}, 5, f.providersErr
}

func (f *fakeAccounts) AddLoginProvider(_ context.Context, by panel.Actor, address string, st panel.ProviderSettings) (int64, error) {
	if err := f.manage(by, "add provider", address, st.Name, st.ClientID, st.ClientSecret, strconv.FormatBool(st.MakesAccounts)); err != nil {
		return 0, err
	}
	return 5, nil
}

func (f *fakeAccounts) SetLoginProvider(_ context.Context, by panel.Actor, id int64, st panel.ProviderSettings) error {
	return f.manage(by, "set provider", fmt.Sprint(id), st.Name, st.ClientID, st.ClientSecret, strconv.FormatBool(st.MakesAccounts))
}

func (f *fakeAccounts) RemoveLoginProvider(_ context.Context, s panel.Session, id int64) error {
	return f.manage(s.Actor(), "remove provider", fmt.Sprint(id))
}

func TestProvidersPage(t *testing.T) {
	rec, _ := request(handlerWith(&fakeAccounts{}), "GET", "/admin/providers", goodToken, nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	wantBody(t, body,
		"<title>Login providers - Cobblestack</title>",
		"&lt;b&gt;Forgejo&lt;/b&gt;", "https://git.example", `value="client-1"`,
		"http://localhost:8080/login/provider/1/callback", "1 user has linked an account there.",
		`action="/admin/providers/1"`, `action="/admin/providers/1/remove"`,
		"http://localhost:8080/login/provider/4/callback", "Nobody has linked an account there.",
		`action="/admin/providers"`, `data-testid="next-callback">http://localhost:8080/login/provider/5/callback</code>`,
	)
	if n := strings.Count(body, `name="accounts" checked`); n != 1 {
		t.Errorf("%d providers make accounts, want Forgejo alone", n)
	}
	if strings.Contains(body, "admin-notice") || strings.Contains(body, "provider-problem") {
		t.Error("the plain page shows a notice or a problem")
	}

	rec, logs := request(handlerWith(&fakeAccounts{providersErr: errors.New("on fire")}), "GET", "/admin/providers", goodToken, nil, nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("without the list: %d, log %q; want 500 and the cause in the log only", rec.Code, logs)
	}
}

// TestAdminBoxes checks that each login provider and each place where alerts go has a box
// of its own, before those that add one.
func TestAdminBoxes(t *testing.T) {
	add := []string{"Notify this browser", "Add a Telegram chat", "Add an ntfy topic", "Add an address, as JSON"}
	for _, tt := range []struct {
		path string
		p    *fakePanel
		want []string
	}{
		{"/admin/providers", demoPanel(), []string{"Codeberg", "<b>Forgejo</b>", "Add a provider"}},
		{"/admin/alerts", demoPanel(), add},
		{"/admin/alerts", alertsPanel(), append([]string{"<b>Anna</b>", "phone", "n8n", "<i>phone</i>", "old"}, add...)},
	} {
		rec, _ := serve(tt.p, http.MethodGet, tt.path, false)
		if got := boxes(t, rec.Body); !slices.Equal(got, tt.want) {
			t.Errorf("%s: boxes %q, want %q", tt.path, got, tt.want)
		}
	}
}

// TestProvidersPage_PublicCallback checks that the callback address is the
// public one, even for an admin who came another way.
func TestProvidersPage_PublicCallback(t *testing.T) {
	site := Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example")}
	rec, _ := request(func(log *slog.Logger) http.Handler { return NewHandler(site, demoPanel(), &fakeAccounts{}, log) },
		"GET", "/admin/providers", goodToken, nil, nil)
	wantBody(t, rec.Body.String(), "https://panel.example/login/provider/4/callback")
	if strings.Contains(rec.Body.String(), "localhost") {
		t.Error("the page shows a callback address that the provider can't send others to")
	}
}

func TestProviderChanges(t *testing.T) {
	const path = "/admin/providers"
	form := url.Values{"address": {"https://new.example"}, "name": {"New"}, "client_id": {"id"}, "client_secret": {"hush"}, "accounts": {"on"}}
	const (
		added   = "add provider|1|https://new.example|New|id|hush|true"
		changed = "set provider|1|4|New|id|hush|true"
		removed = "remove provider|1|4"
	)
	problems := &panel.ProblemsError{What: panel.ErrInvalidProvider, Problems: []string{"No name.", "No client ID."}}
	typed := []string{`value="New"`, `value="id"`}
	tests := []struct {
		name       string
		givePath   string
		giveErr    error
		wantCode   int
		wantChange string
		want       []string
		wantLog    string
	}{
		{name: "added", givePath: path, wantCode: http.StatusOK, wantChange: added, want: []string{"Added New.", "http://localhost:8080/login/provider/5/callback"}},
		{name: "changed", givePath: path + "/4", wantCode: http.StatusOK, wantChange: changed, want: []string{"Saved New."}},
		{name: "removed", givePath: path + "/4/remove", wantCode: http.StatusOK, wantChange: removed, want: []string{"Removed the provider"}},
		{
			name: "problems", givePath: path, giveErr: fmt.Errorf("add: %w", problems), wantCode: http.StatusBadRequest, wantChange: added,
			want: append(typed, "No name.", "No client ID.", `value="https://new.example"`),
		},
		{name: "a change with problems", givePath: path + "/4", giveErr: problems, wantCode: http.StatusBadRequest, wantChange: changed, want: append(typed, "No name.")},
		{name: "not an address", givePath: path, giveErr: oidc.ErrAddress, wantCode: http.StatusBadRequest, wantChange: added, want: append(typed, "The address must be")},
		{
			name: "nobody there", givePath: path, giveErr: fmt.Errorf("%w: dial tcp 10.0.0.9", oidc.ErrUnavailable), wantCode: http.StatusBadGateway,
			wantChange: added, want: append(typed, "No login provider answers"), wantLog: "10.0.0.9",
		},
		{name: "taken", givePath: path, giveErr: panel.ErrProviderTaken, wantCode: http.StatusConflict, wantChange: added, want: append(typed, "already")},
		{name: "gone", givePath: path + "/4/remove", giveErr: panel.ErrProviderNotFound, wantCode: http.StatusNotFound, wantChange: removed, want: []string{"gone already"}},
		{name: "broken", givePath: path + "/4", giveErr: errors.New("10.0.0.9 on fire"), wantCode: http.StatusInternalServerError, wantChange: changed, wantLog: "10.0.0.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{adminErr: tt.giveErr}
			rec, logs := request(handlerWith(a), "POST", tt.givePath, goodToken, form, nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode {
				t.Errorf("status %d, want %d", rec.Code, tt.wantCode)
			}
			if got := strings.Join(a.changes, ","); got != tt.wantChange {
				t.Errorf("changes = %q, want %q", got, tt.wantChange)
			}
			wantBody(t, body, tt.want...)
			if strings.Contains(body, "hush") || strings.Contains(body, "10.0.0.9") {
				t.Errorf("the page shows the client secret or a cause: %s", body)
			}
			if strings.Contains(logs, "hush") || !strings.Contains(logs, tt.wantLog) || tt.wantLog == "" && logs != "" {
				t.Errorf("log %q, want %q and no secret", logs, tt.wantLog)
			}
			if refused := tt.giveErr != nil; refused == strings.Contains(body, "admin-notice") {
				t.Errorf("refused: %v, but the page says otherwise", refused)
			}
		})
	}
}

func TestProviderPages_Refused(t *testing.T) {
	for _, tt := range []struct {
		name, token, method, path string
		wantCode                  int
	}{
		{name: "the page as a non-admin", token: bobToken, method: "GET", path: "", wantCode: http.StatusForbidden},
		{name: "add as a non-admin", token: bobToken, method: "POST", path: "", wantCode: http.StatusForbidden},
		{name: "change as a non-admin", token: bobToken, method: "POST", path: "/1", wantCode: http.StatusForbidden},
		{name: "remove as a non-admin", token: bobToken, method: "POST", path: "/1/remove", wantCode: http.StatusForbidden},
		{name: "no session", method: "GET", path: "", wantCode: http.StatusSeeOther},
		{name: "remove without a session", method: "POST", path: "/1/remove", wantCode: http.StatusSeeOther},
		{name: "change a bad id", token: goodToken, method: "POST", path: "/x", wantCode: http.StatusNotFound},
		{name: "remove a bad id", token: goodToken, method: "POST", path: "/0/remove", wantCode: http.StatusNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{}
			rec, _ := request(handlerWith(a), tt.method, "/admin/providers"+tt.path, tt.token, url.Values{}, nil)
			if rec.Code != tt.wantCode || len(a.changes) != 0 || strings.Contains(rec.Body.String(), "client") {
				t.Errorf("status %d, changes %v, body %q; want a bare %d", rec.Code, a.changes, rec.Body, tt.wantCode)
			}
		})
	}
	big := url.Values{"name": {strings.Repeat("x", maxForm)}}
	for _, path := range []string{"", "/1"} {
		a := &fakeAccounts{}
		if rec, _ := request(handlerWith(a), "POST", "/admin/providers"+path, goodToken, big, nil); rec.Code != http.StatusBadRequest || len(a.changes) != 0 {
			t.Errorf("oversized form: %d, changes %v; want 400 and none", rec.Code, a.changes)
		}
	}
}

func TestSiteOrigin(t *testing.T) {
	public := Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example:8443")}
	for _, tt := range []struct {
		name   string
		site   Site
		give   string
		want   string
		wantOK bool
	}{
		{"the public URL", public, "Panel.example:8443", "https://panel.example:8443", true},
		{"this machine, behind a public URL", public, "localhost:8080", "https://panel.example:8443", false},
		{"development", Site{Port: "8080"}, "LOCALHOST:8080", "http://localhost:8080", true},
		{"development by address", Site{Port: "8080"}, "127.0.0.1:8080", "http://127.0.0.1:8080", true},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = tt.give
		if got, ok := tt.site.origin(req); got != tt.want || ok != tt.wantOK {
			t.Errorf("%s: origin = %q, %v; want %q, %v", tt.name, got, ok, tt.want, tt.wantOK)
		}
	}
}
