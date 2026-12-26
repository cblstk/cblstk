package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc/oidctest"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// atProvider is where the fake accounts send a browser.
var atProvider = panel.ToProvider{Provider: "Forgejo", URL: "https://git.example/authorize?state=STATE&client_id=x", Browser: "STATE"}

func (f *fakeAccounts) ProviderButtons(context.Context) ([]panel.ProviderButton, error) {
	return []panel.ProviderButton{{ID: 4, Name: "Codeberg"}, {ID: 1, Name: "<b>Forgejo</b>"}}, f.providersErr
}

func (f *fakeAccounts) ProviderLinks(context.Context, panel.Session) ([]panel.ProviderLink, error) {
	return f.links, f.providersErr
}

func (f *fakeAccounts) BeginProviderLogin(_ context.Context, provider int64, callback, clientIP string) (panel.ToProvider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins = append(f.logins, fmt.Sprintf("provider %d|%s|%s", provider, callback, clientIP))
	if f.loginErr != nil {
		return panel.ToProvider{}, f.loginErr
	}
	return atProvider, nil
}

func (f *fakeAccounts) BeginLink(_ context.Context, s panel.Session, provider int64, password, code, callback string) (panel.ToProvider, error) {
	if err := f.change(s, "begin link", fmt.Sprint(provider), password, code, callback); err != nil {
		return panel.ToProvider{}, err
	}
	return atProvider, nil
}

// AnswerFromProvider answers a login, or a link if the code says so.
func (f *fakeAccounts) AnswerFromProvider(_ context.Context, from panel.FromProvider, current panel.Session) (panel.ProviderAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins = append(f.logins, fmt.Sprintf("answer %d|%s|%s|%s|%s", from.Provider, from.State, from.Code, from.Browser, current.User.Username))
	answer := panel.ProviderAnswer{Provider: "Forgejo", Linking: from.Code == "link"}
	if f.loginErr == nil && !answer.Linking {
		answer.Token = goodToken
	}
	return answer, f.loginErr
}

func (f *fakeAccounts) Unlink(_ context.Context, s panel.Session, provider int64, password, code string) error {
	return f.change(s, "unlink", fmt.Sprint(provider), password, code)
}

// cookieNamed is the cookie that rec sets, or nil.
func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestLoginPage_Providers(t *testing.T) {
	rec, _ := request(handlerWith(&fakeAccounts{}), "GET", "/login?next=%2Fservers%2F1%3Fa%3Db%26c", "", nil, nil)
	wantBody(t, rec.Body.String(),
		`href="/login/provider/4?next=%2Fservers%2F1%3Fa%3Db%26c"`, "Log in with Codeberg",
		`href="/login/provider/1?next=`, "Log in with &lt;b&gt;Forgejo&lt;/b&gt;")

	public := Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example")}
	h := func(log *slog.Logger) http.Handler { return NewHandler(public, demoPanel(), &fakeAccounts{}, log) }
	if rec, _ := request(h, "GET", "/login", "", nil, nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "/login/provider/") {
		t.Errorf("%d; at an address that no provider sends anyone back to, want a login page without them", rec.Code)
	}

	rec, logs := request(handlerWith(&fakeAccounts{providersErr: errors.New("on fire")}), "GET", "/login", "", nil, nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("without the list: %d, log %q; want 500 and the cause in the log only", rec.Code, logs)
	}
}

func TestBeginProviderLogin(t *testing.T) {
	const begun = "provider 1|http://localhost:8080/login/provider/1/callback|192.0.2.7"
	tests := []struct {
		name         string
		giveTarget   string
		giveToken    string
		giveHeader   http.Header
		giveErr      error
		wantCode     int
		wantLocation string
		wantLogin    string
		wantBody     string
		wantLog      string
	}{
		{name: "sent there", giveTarget: "1?next=/servers/1", wantCode: http.StatusSeeOther, wantLocation: atProvider.URL, wantLogin: begun},
		{name: "logged in already", giveTarget: "1?next=/servers/1", giveToken: goodToken, wantCode: http.StatusSeeOther, wantLocation: "/servers/1"},
		{name: "logged in already, and never to another site", giveTarget: "1?next=https://evil.example", giveToken: goodToken, wantCode: http.StatusSeeOther, wantLocation: "/"},
		{
			name: "another site can't use up the tries", giveTarget: "1?next=/servers/1", giveHeader: http.Header{"Sec-Fetch-Site": {"cross-site"}},
			wantCode: http.StatusSeeOther, wantLocation: "/login?next=%2Fservers%2F1",
		},
		{name: "no number", giveTarget: "x", wantCode: http.StatusNotFound, wantBody: "not found"},
		{
			name: "too many", giveTarget: "1", giveErr: panel.ErrTooManyAttempts, wantCode: http.StatusTooManyRequests, wantLogin: begun,
			wantBody: "Too many attempts",
		},
		{
			name: "provider down", giveTarget: "1?next=/servers/1", giveErr: fmt.Errorf("%w: dial tcp 10.0.0.9", oidc.ErrUnavailable), wantCode: http.StatusBadGateway,
			wantLogin: begun, wantBody: `name="next" value="/servers/1"`, wantLog: "10.0.0.9",
		},
		{name: "gone", giveTarget: "1", giveErr: panel.ErrProviderNotFound, wantCode: http.StatusNotFound, wantLogin: begun, wantBody: "no longer"},
		{name: "broken", giveTarget: "1", giveErr: errors.New("10.0.0.9 on fire"), wantCode: http.StatusInternalServerError, wantLogin: begun, wantLog: "on fire"},
		{name: "broken session", giveTarget: "1", giveToken: brokenToken, wantCode: http.StatusInternalServerError, wantLog: "on fire"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{loginErr: tt.giveErr}
			rec, logs := request(handlerWith(a), "GET", "/login/provider/"+tt.giveTarget, tt.giveToken, nil, tt.giveHeader)
			if rec.Code != tt.wantCode || rec.Header().Get("Location") != tt.wantLocation {
				t.Errorf("%d to %q, want %d to %q", rec.Code, rec.Header().Get("Location"), tt.wantCode, tt.wantLocation)
			}
			if got := strings.Join(a.logins, ","); got != tt.wantLogin {
				t.Errorf("logins = %q, want %q", got, tt.wantLogin)
			}
			if body := rec.Body.String(); !strings.Contains(body, tt.wantBody) || strings.Contains(body, "10.0.0.9") {
				t.Errorf("body %q, want %q and no cause", body, tt.wantBody)
			}
			if !strings.Contains(logs, tt.wantLog) {
				t.Errorf("log %q lacks %q", logs, tt.wantLog)
			}
			c := cookieNamed(rec, providerCookie)
			if sent := tt.wantLocation == atProvider.URL; sent != (c != nil) {
				t.Fatalf("cookie %v, want one: %v", c, sent)
			}
			if c != nil && (!c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 600 || c.Path != "/login/provider/") {
				t.Errorf("cookie %v; want one for scripts to never read, for ten minutes and these addresses", c)
			}
		})
	}
	t.Run("not at the public URL", func(t *testing.T) {
		site := Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example")}
		a := &fakeAccounts{}
		h := func(log *slog.Logger) http.Handler { return NewHandler(site, demoPanel(), a, log) }
		if rec, _ := request(h, "GET", "/login/provider/1", "", nil, nil); rec.Code != http.StatusNotFound || len(a.logins) != 0 {
			t.Errorf("%d with logins %v, want 404 and none", rec.Code, a.logins)
		}
	})
}

func TestBeginProviderLogin_PublicURL(t *testing.T) {
	site := Site{Port: "8080", Public: mustPublicURL(t, "https://localhost:8080")} // request's host
	a := &fakeAccounts{}
	h := func(log *slog.Logger) http.Handler { return NewHandler(site, demoPanel(), a, log) }
	rec, _ := request(h, "GET", "/login/provider/1", "", nil, nil)
	if got := strings.Join(a.logins, ","); got != "provider 1|https://localhost:8080/login/provider/1/callback|192.0.2.7" {
		t.Errorf("logins = %q, want one with the public callback address", got)
	}
	if c := cookieNamed(rec, providerCookie); c == nil || !c.Secure {
		t.Errorf("cookie %v, want one for https only", c)
	}
}

// comeBack begins a login that goes on to next, then brings the browser, with
// token if it is logged in, back from the provider with query.
func comeBack(t *testing.T, a *fakeAccounts, next, token, query string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	loginErr := a.loginErr
	a.loginErr = nil
	rec, _ := request(handlerWith(a), "GET", "/login/provider/1?next="+url.QueryEscape(next), "", nil, nil)
	c := cookieNamed(rec, providerCookie)
	if c == nil {
		t.Fatalf("no cookie: %d", rec.Code)
	}
	a.loginErr, a.logins = loginErr, nil
	header := http.Header{"Cookie": {c.Name + "=" + c.Value}, "Sec-Fetch-Site": {"cross-site"}}
	return request(handlerWith(a), "GET", "/login/provider/1/callback?"+query, token, nil, header)
}

func TestProviderCallback_Login(t *testing.T) {
	const query = "state=STATE&code=CODE"
	const page = "/servers/1/files?dir=a%26b;c"
	tests := []struct {
		name         string
		giveNext     string
		giveErr      error
		wantCode     int
		wantLocation string
		wantBody     string
	}{
		{name: "logged in", giveNext: page, wantCode: http.StatusSeeOther, wantLocation: page},
		{name: "never to another site", giveNext: "https://evil.example", wantCode: http.StatusSeeOther, wantLocation: "/"},
		{name: "a page too long for a cookie", giveNext: "/" + strings.Repeat("x", 5000), wantCode: http.StatusSeeOther, wantLocation: "/"},
		{name: "too late", giveErr: panel.ErrProviderExpired, wantCode: http.StatusBadRequest, wantBody: "start again"},
		{name: "refused", giveErr: fmt.Errorf("%w: 10.0.0.9", panel.ErrBadLogin), wantCode: http.StatusUnauthorized, wantBody: "did not confirm"},
		{name: "not linked", giveErr: panel.ErrNotLinked, wantCode: http.StatusForbidden, wantBody: "Nobody here has linked that account"},
		{name: "name taken", giveErr: panel.ErrUsernameTaken, wantCode: http.StatusConflict, wantBody: "is taken here"},
		{name: "not a name", giveErr: panel.ErrInvalidUsername, wantCode: http.StatusConflict, wantBody: "can&#39;t be one here"},
		{name: "provider down", giveErr: fmt.Errorf("%w: 10.0.0.9", oidc.ErrUnavailable), wantCode: http.StatusBadGateway, wantBody: "try again later"},
		{name: "broken", giveErr: errors.New("10.0.0.9 on fire"), wantCode: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{loginErr: tt.giveErr}
			rec, logs := comeBack(t, a, tt.giveNext, "", query)
			if rec.Code != tt.wantCode || rec.Header().Get("Location") != tt.wantLocation {
				t.Errorf("%d to %q, want %d to %q", rec.Code, rec.Header().Get("Location"), tt.wantCode, tt.wantLocation)
			}
			if got := strings.Join(a.logins, ","); got != "answer 1|STATE|CODE|STATE|" {
				t.Errorf("logins = %q, want the answer with the cookie's state", got)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.wantBody) || strings.Contains(body, "10.0.0.9") {
				t.Errorf("body %q, want %q and no cause", body, tt.wantBody)
			}
			c := cookieNamed(rec, sessionCookie)
			if tt.giveErr == nil {
				if c == nil || c.Value != goodToken || !c.HttpOnly {
					t.Errorf("session cookie %v, want the token", c)
				}
				return
			}
			if c != nil {
				t.Errorf("a refused login got the session cookie %v", c)
			}
			if logs == "" {
				t.Error("why the login failed is not in the log")
			}
			if tt.wantBody != "" {
				wantBody(t, body, `data-testid="login"`)
			}
		})
	}
	t.Run("without the cookie", func(t *testing.T) {
		a := &fakeAccounts{loginErr: panel.ErrProviderExpired}
		_, _ = request(handlerWith(a), "GET", "/login/provider/1/callback?"+query, "", nil, nil)
		if got := strings.Join(a.logins, ","); got != "answer 1|STATE|CODE||" {
			t.Errorf("logins = %q, want an answer from no browser", got)
		}
	})
	t.Run("no number", func(t *testing.T) {
		a := &fakeAccounts{}
		if rec, _ := request(handlerWith(a), "GET", "/login/provider/x/callback?"+query, "", nil, nil); rec.Code != http.StatusNotFound || len(a.logins) != 0 {
			t.Errorf("%d with logins %v, want 404 and none", rec.Code, a.logins)
		}
	})
	t.Run("broken session", func(t *testing.T) {
		a := &fakeAccounts{}
		rec, _ := request(handlerWith(a), "GET", "/login/provider/1/callback?"+query, brokenToken, nil, nil)
		if rec.Code != http.StatusInternalServerError || len(a.logins) != 0 {
			t.Errorf("%d with logins %v, want 500 and none: it may be a link", rec.Code, a.logins)
		}
	})
}

func TestProviderCallback_Link(t *testing.T) {
	const query = "state=STATE&code=link"
	tests := []struct {
		name      string
		giveToken string
		giveErr   error
		wantCode  int
		wantPage  string // data-testid
		wantBody  string
	}{
		{name: "linked", giveToken: bobToken, wantCode: http.StatusOK, wantPage: "settings", wantBody: "Linked. You can log in with Forgejo from now on."},
		{name: "canceled", giveToken: bobToken, giveErr: oidc.ErrRefused, wantCode: http.StatusBadRequest, wantPage: "settings", wantBody: "did not confirm"},
		{name: "linked already", giveToken: bobToken, giveErr: panel.ErrLinked, wantCode: http.StatusConflict, wantPage: "settings", wantBody: "You have linked an account there already"},
		{name: "someone else's", giveToken: bobToken, giveErr: panel.ErrLinkTaken, wantCode: http.StatusConflict, wantPage: "settings", wantBody: "Another user has linked that account"},
		{name: "session ended meanwhile", giveToken: bobToken, giveErr: panel.ErrNoSession, wantCode: http.StatusUnauthorized, wantPage: "settings", wantBody: "log in again"},
		{name: "too late", giveToken: bobToken, giveErr: panel.ErrProviderExpired, wantCode: http.StatusBadRequest, wantPage: "settings", wantBody: "start again"},
		{name: "logged out meanwhile", giveErr: panel.ErrProviderExpired, wantCode: http.StatusBadRequest, wantPage: "login", wantBody: "start again"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{loginErr: tt.giveErr}
			rec, _ := comeBack(t, a, "", tt.giveToken, query)
			body := rec.Body.String()
			if rec.Code != tt.wantCode {
				t.Errorf("status %d, want %d", rec.Code, tt.wantCode)
			}
			wantBody(t, body, `data-testid="`+tt.wantPage+`"`, tt.wantBody)
			if tt.giveErr != nil && strings.Contains(body, "account-notice") {
				t.Error("a failed link is shown as done")
			}
			if rec.Header().Get("Cache-Control") != "no-store" || cookieNamed(rec, sessionCookie) != nil {
				t.Errorf("headers %v; want no-store and the session as it was", rec.Header())
			}
			if tt.giveToken != "" {
				wantBody(t, body, `<span class="username">bob</span>`)
			}
		})
	}
}

// TestProviderCallback_UnknownWhileLoggedIn checks that a login the panel doesn't
// know, so not whether it was a link either, doesn't show a user who is logged in
// the login page.
func TestProviderCallback_UnknownWhileLoggedIn(t *testing.T) {
	rec, _ := comeBack(t, &fakeAccounts{loginErr: panel.ErrProviderExpired}, "", bobToken, "state=OLD&code=CODE")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", rec.Code)
	}
	wantBody(t, rec.Body.String(), `data-testid="settings"`, `<span class="username">bob</span>`, "start again")
}

func TestProviderLinkChanges(t *testing.T) {
	form := url.Values{"provider": {"1"}, "password": {"pw"}, "code": {"123456"}}
	const (
		begun    = "alice|begin link|1|pw|123456|http://localhost:8080/login/provider/1/callback"
		unlinked = "alice|unlink|1|pw|123456"
	)
	tests := []struct {
		name       string
		givePath   string
		giveErr    error
		wantCode   int
		wantChange string
		wantBody   string
	}{
		{name: "begun", givePath: "link", wantCode: http.StatusOK, wantChange: begun, wantBody: "Continue to Forgejo"},
		{name: "wrong password", givePath: "link", giveErr: panel.ErrWrongPassword, wantCode: http.StatusBadRequest, wantChange: begun, wantBody: "Wrong password."},
		{name: "no password", givePath: "link", giveErr: panel.ErrNoPassword, wantCode: http.StatusConflict, wantChange: begun, wantBody: "has no password"},
		{name: "provider down", givePath: "link", giveErr: oidc.ErrUnavailable, wantCode: http.StatusBadGateway, wantChange: begun, wantBody: "try again later"},
		{name: "gone", givePath: "link", giveErr: panel.ErrProviderNotFound, wantCode: http.StatusNotFound, wantChange: begun, wantBody: "no longer"},
		{name: "unlinked", givePath: "unlink", wantCode: http.StatusOK, wantChange: unlinked, wantBody: "Link removed. Your other sessions have ended."},
		{name: "not linked", givePath: "unlink", giveErr: panel.ErrLinkNotFound, wantCode: http.StatusNotFound, wantChange: unlinked, wantBody: "already gone"},
		{name: "broken", givePath: "unlink", giveErr: errors.New("on fire"), wantCode: http.StatusInternalServerError, wantChange: unlinked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{accountErr: tt.giveErr}
			rec, _ := request(handlerWith(a), "POST", "/account/providers/"+tt.givePath, goodToken, form, nil)
			body := rec.Body.String()
			if rec.Code != tt.wantCode || !strings.Contains(body, tt.wantBody) || strings.Contains(body, "fire") {
				t.Errorf("%d %s; want %d and %q", rec.Code, body, tt.wantCode, tt.wantBody)
			}
			if got := strings.Join(a.changes, ","); got != tt.wantChange {
				t.Errorf("changes = %q, want %q", got, tt.wantChange)
			}
			sent := tt.givePath == "link" && tt.giveErr == nil
			link := strings.Contains(body, `href="`+html.EscapeString(atProvider.URL)+`"`)
			if cookie := cookieNamed(rec, providerCookie) != nil; link != sent || cookie != sent {
				t.Errorf("the link there: %v, the cookie: %v; want %v", link, cookie, sent)
			}
		})
	}
	t.Run("without a session", func(t *testing.T) {
		a := &fakeAccounts{}
		for _, path := range []string{"link", "unlink"} {
			if rec, _ := request(handlerWith(a), "POST", "/account/providers/"+path, "", form, nil); rec.Header().Get("Location") != "/login" || len(a.changes) != 0 {
				t.Errorf("%s: %d with changes %v, want the login page and none", path, rec.Code, a.changes)
			}
		}
	})
	t.Run("not at the public URL", func(t *testing.T) {
		site := Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example")}
		a := &fakeAccounts{links: []panel.ProviderLink{{Provider: 1, Name: "Forgejo"}, {Provider: 4, Name: "Codeberg", Linked: true, As: "alice"}}}
		h := func(log *slog.Logger) http.Handler { return NewHandler(site, demoPanel(), a, log) }
		if rec, _ := request(h, "POST", "/account/providers/link", goodToken, form, nil); rec.Code != http.StatusNotFound || len(a.changes) != 0 {
			t.Errorf("%d with changes %v, want 404 and none", rec.Code, a.changes)
		}
		rec, _ := request(h, "GET", "/account", goodToken, nil, nil)
		body := rec.Body.String()
		wantBody(t, body, `action="/account/providers/unlink"`, "only at https://panel.example")
		if strings.Contains(body, `action="/account/providers/link"`) {
			t.Error("the page offers a link that can't come back")
		}
	})
}

func TestAccountPage_Providers(t *testing.T) {
	const link, unlink = `action="/account/providers/link"`, `action="/account/providers/unlink"`
	linked := panel.ProviderLink{Provider: 4, Name: "Codeberg", Linked: true, As: "<i>al</i>"}
	free := panel.ProviderLink{Provider: 1, Name: "Forgejo"}
	tests := []struct {
		name   string
		give   []panel.ProviderLink
		want   []string
		wantNo []string
	}{
		{name: "none set up", wantNo: []string{link, unlink, "Other logins"}},
		{name: "one of two", give: []panel.ProviderLink{linked, free}, want: []string{link, unlink, "Codeberg", "&lt;i&gt;al&lt;/i&gt;", "Forgejo"}},
		{name: "all linked", give: []panel.ProviderLink{linked}, want: []string{unlink}, wantNo: []string{link}},
		{name: "none linked", give: []panel.ProviderLink{free}, want: []string{link}, wantNo: []string{unlink}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := request(handlerWith(&fakeAccounts{links: tt.give}), "GET", "/account", goodToken, nil, nil)
			wantBody(t, rec.Body.String(), tt.want...)
			for _, no := range tt.wantNo {
				if strings.Contains(rec.Body.String(), no) {
					t.Errorf("the page has %q", no)
				}
			}
		})
	}

	// An account without a password can confirm nothing, so it is offered nothing.
	rec, _ := request(handlerWith(&fakeAccounts{links: []panel.ProviderLink{linked, free}}), "GET", "/account", daveToken, nil, nil)
	body := rec.Body.String()
	wantBody(t, body, `data-testid="no-password"`, "Codeberg handles your login", "&lt;i&gt;al&lt;/i&gt;")
	for _, no := range []string{`action="/account`, "totp", "passkey.js", `type="password"`} {
		if strings.Contains(body, no) {
			t.Errorf("without a password, the page has %q", no)
		}
	}
	rec, _ = request(handlerWith(&fakeAccounts{}), "GET", "/account", daveToken, nil, nil)
	wantBody(t, rec.Body.String(), "no linked account, so you can't log in again")
	users, _ := request(handlerWith(&fakeAccounts{}), "GET", "/admin/users", goodToken, nil, nil)
	if n := strings.Count(users.Body.String(), "no password"); n != 1 {
		t.Errorf("%d users without a password on the Users page, want dave alone", n)
	}

	rec, logs := request(handlerWith(&fakeAccounts{providersErr: errors.New("on fire")}), "GET", "/account", goodToken, nil, nil)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(logs, "on fire") {
		t.Errorf("account page without its links: %d, log %q; want 500 and the cause", rec.Code, logs)
	}
}

// TestProvidersWithRealAccounts goes the whole way through the pages with the
// provider in software: an admin sets it up, bob links his account and logs in
// with it, and a stranger gets an account of their own.
func TestProvidersWithRealAccounts(t *testing.T) {
	fake := oidctest.New(t)
	before := http.DefaultTransport
	http.DefaultTransport = oidctest.Transport(fake) // what the panel asks providers with
	t.Cleanup(func() { http.DefaultTransport = before })

	a, rootPassword := realAccounts(t, "root")
	if err := a.SetAdmin(t.Context(), panel.CLI, 1, true); err != nil {
		t.Fatal(err)
	}
	_, bobPassword, err := a.CreateUser(t.Context(), panel.CLI, "bob", false)
	if err != nil {
		t.Fatal(err)
	}
	h := handlerWith(a)
	session := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		c := cookieNamed(rec, sessionCookie)
		if c == nil {
			t.Fatalf("not logged in: %d %s", rec.Code, rec.Body)
		}
		return c.Value
	}
	login := func(name, password string) string {
		t.Helper()
		rec, _ := request(h, "POST", "/login", "", url.Values{"username": {name}, "password": {password}}, nil)
		return session(rec)
	}
	// back is the browser that rec sent to the provider, at address: it logs in
	// there and comes back.
	back := func(rec *httptest.ResponseRecorder, address, token string) *httptest.ResponseRecorder {
		t.Helper()
		answer, err := fake.LogIn(address)
		c := cookieNamed(rec, providerCookie)
		if err != nil || c == nil {
			t.Fatalf("at the provider: %v, with the cookie %v", err, c)
		}
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		callback := strings.TrimPrefix(u.Query().Get("redirect_uri"), "http://localhost:8080")
		rec, _ = request(h, "GET", callback+"?"+answer.Encode(), token, nil, http.Header{"Cookie": {c.Name + "=" + c.Value}})
		return rec
	}
	withProvider := func() *httptest.ResponseRecorder {
		t.Helper()
		rec, _ := request(h, "GET", "/login/provider/1", "", nil, nil)
		return back(rec, rec.Header().Get("Location"), "")
	}

	add := url.Values{"address": {fake.URL}, "name": {"Forgejo"}, "client_id": {oidctest.ClientID}, "client_secret": {oidctest.ClientSecret}}
	root := login("root", rootPassword)
	rec, _ := request(h, "POST", "/admin/providers", root, add, nil)
	wantBody(t, rec.Body.String(), "Added Forgejo.", "http://localhost:8080/login/provider/1/callback")
	if rec := withProvider(); rec.Code != http.StatusForbidden {
		t.Errorf("a login before the link: %d, want 403", rec.Code)
	}

	bobs := login("bob", bobPassword)
	rec, _ = request(h, "POST", "/account/providers/link", bobs, url.Values{"provider": {"1"}, "password": {bobPassword}}, nil)
	to := regexp.MustCompile(`href="(https://[^"]*)"`).FindStringSubmatch(rec.Body.String())
	if to == nil {
		t.Fatalf("no link to the provider: %d %s", rec.Code, rec.Body)
	}
	wantBody(t, back(rec, html.UnescapeString(to[1]), bobs).Body.String(), "Linked.")
	page, _ := request(h, "GET", "/account", session(withProvider()), nil, nil)
	wantBody(t, page.Body.String(), `<span class="username">bob</span>`)

	add.Set("accounts", "on")
	add.Del("client_secret")
	if rec, _ := request(h, "POST", "/admin/providers/1", root, add, nil); rec.Code != http.StatusOK {
		t.Fatalf("change the provider: %d %s", rec.Code, rec.Body)
	}
	fake.Subject, fake.Username = "43", "Stranger"
	page, _ = request(h, "GET", "/account", session(withProvider()), nil, nil)
	wantBody(t, page.Body.String(), `<span class="username">stranger</span>`, "Forgejo handles your login")
}
