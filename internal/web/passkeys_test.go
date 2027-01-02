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
	"time"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/auth/authtest"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakeAccounts) BeginPasskeyLogin(site cblauth.PasskeyOrigin, clientIP string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins = append(f.logins, "passkey at "+site.Host()+"|"+clientIP)
	return `{"challenge":"x"}`, f.loginErr
}

func (f *fakeAccounts) PasskeyLogin(_ context.Context, answer []byte) (string, panel.Session, error) {
	if f.loginErr != nil {
		return "", panel.Session{}, f.loginErr
	}
	if string(answer) != "alice's answer" {
		return "", panel.Session{}, fmt.Errorf("%w: a bad signature", panel.ErrBadLogin)
	}
	return goodToken, panel.Session{User: alice}, nil
}

func (f *fakeAccounts) Passkeys(context.Context, panel.Session) ([]panel.Passkey, error) {
	return f.passkeys, f.passkeysErr
}

func (f *fakeAccounts) BeginPasskey(_ context.Context, s panel.Session, site cblauth.PasskeyOrigin, password, code, name string) (string, error) {
	if err := f.change(s, "begin passkey", site.Host(), password, code, name); err != nil {
		return "", err
	}
	return `{"challenge":"x"}`, nil
}

func (f *fakeAccounts) AddPasskey(_ context.Context, s panel.Session, answer []byte) error {
	return f.change(s, "add passkey", string(answer))
}

func (f *fakeAccounts) RemovePasskey(_ context.Context, s panel.Session, id int64, password, code string) error {
	return f.change(s, "remove passkey", fmt.Sprint(id), password, code)
}

func TestSitePasskeyOrigin(t *testing.T) {
	public := Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example:8443")}
	tests := []struct {
		name string
		site Site
		give string
		want string // the host passkeys are for, "" for none
	}{
		{name: "the public URL", site: public, give: "Panel.example:8443", want: "panel.example"},
		{name: "this machine, behind a public URL", site: public, give: "localhost:8080"},
		{name: "a public URL that is an address", site: Site{Public: mustPublicURL(t, "https://192.0.2.1")}, give: "192.0.2.1"},
		{name: "development", site: Site{Port: "8080"}, give: "LOCALHOST:8080", want: "localhost"},
		{name: "development by address", site: Site{Port: "8080"}, give: "127.0.0.1:8080"},
		{name: "development by IPv6 address", site: Site{Port: "8080"}, give: "[::1]:8080"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Host = tt.give
			o, ok := tt.site.passkeyOrigin(req)
			if o.Host() != tt.want || ok != (tt.want != "") {
				t.Errorf("passkeyOrigin(%q) = host %q, %v; want %q", tt.give, o.Host(), ok, tt.want)
			}
		})
	}
}

// atAddress is request for a browser that reached the panel by address.
func atAddress(a Accounts, method, target, token string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	rec := httptest.NewRecorder()
	handlerWith(a)(slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
	return rec
}

func TestPasskeyLogin(t *testing.T) {
	form := url.Values{"answer": {"alice's answer"}, "next": {"/servers/1"}}
	tests := []struct {
		name         string
		giveForm     url.Values
		giveErr      error
		wantCode     int
		wantLocation string
		wantBody     string
		wantLog      string
	}{
		{name: "logged in", giveForm: form, wantCode: http.StatusSeeOther, wantLocation: "/servers/1"},
		{
			name: "never to another site", giveForm: url.Values{"answer": {"alice's answer"}, "next": {"https://evil.example"}},
			wantCode: http.StatusSeeOther, wantLocation: "/",
		},
		{
			name: "refused", giveForm: url.Values{"answer": {"mallory's"}, "next": {"/servers/1"}}, wantCode: http.StatusUnauthorized,
			wantBody: "That passkey can&#39;t log you in", wantLog: "a bad signature",
		},
		{
			name: "too late", giveForm: form, giveErr: panel.ErrPasskeyExpired, wantCode: http.StatusUnauthorized,
			wantBody: "That took too long: try again.",
		},
		{
			name: "broken", giveForm: form, giveErr: errors.New("database on fire"), wantCode: http.StatusInternalServerError,
			wantLog: "on fire",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, logs := request(handlerWith(&fakeAccounts{loginErr: tt.giveErr}), "POST", "/login/passkey", "", tt.giveForm, nil)
			if rec.Code != tt.wantCode || rec.Header().Get("Location") != tt.wantLocation {
				t.Errorf("status %d to %q, want %d to %q", rec.Code, rec.Header().Get("Location"), tt.wantCode, tt.wantLocation)
			}
			cookies := rec.Result().Cookies()
			if loggedIn := tt.wantLocation != ""; loggedIn != (len(cookies) == 1 && cookies[0].Value == goodToken && cookies[0].HttpOnly) {
				t.Errorf("cookies %v, want the session's: %v", cookies, loggedIn)
			}
			if body := rec.Body.String(); !strings.Contains(body, tt.wantBody) || tt.wantLog != "" && strings.Contains(body, tt.wantLog) {
				t.Errorf("body %q, want %q and no cause", body, tt.wantBody)
			}
			if !strings.Contains(logs, tt.wantLog) {
				t.Errorf("log %q lacks %q", logs, tt.wantLog)
			}
		})
	}
}

func TestBeginPasskeyLogin(t *testing.T) {
	tests := []struct {
		name     string
		giveErr  error
		wantCode int
		wantBody string
	}{
		{name: "options", wantCode: http.StatusOK, wantBody: `{"challenge":"x"}`},
		{name: "too many", giveErr: panel.ErrTooManyAttempts, wantCode: http.StatusTooManyRequests, wantBody: "Too many attempts"},
		{name: "broken", giveErr: errors.New("on fire"), wantCode: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{loginErr: tt.giveErr}
			rec, _ := request(handlerWith(a), "POST", "/login/passkey/begin", "", url.Values{}, nil)
			if rec.Code != tt.wantCode || !strings.Contains(rec.Body.String(), tt.wantBody) || strings.Contains(rec.Body.String(), "fire") {
				t.Errorf("%d %q, want %d %q", rec.Code, rec.Body, tt.wantCode, tt.wantBody)
			}
			if got := strings.Join(a.logins, ","); got != "passkey at localhost|192.0.2.7" {
				t.Errorf("logins = %q, want one at localhost, counted against the client", got)
			}
		})
	}
	t.Run("at an address", func(t *testing.T) {
		a := &fakeAccounts{}
		if rec := atAddress(a, "POST", "/login/passkey/begin", "", nil); rec.Code != http.StatusNotFound || len(a.logins) != 0 {
			t.Errorf("%d with logins %v, want 404 and none", rec.Code, a.logins)
		}
	})
	t.Run("from another site", func(t *testing.T) {
		rec, _ := request(handlerWith(&fakeAccounts{}), "POST", "/login/passkey/begin", "", url.Values{}, http.Header{"Sec-Fetch-Site": {"cross-site"}})
		if rec.Code != http.StatusForbidden {
			t.Errorf("%d, want 403", rec.Code)
		}
	})
}

func TestPasskeyChanges(t *testing.T) {
	begin := url.Values{"password": {"pw"}, "code": {"123456"}, "name": {"My phone"}}
	add := url.Values{"answer": {"{}"}}
	remove := url.Values{"passkey": {"7"}, "password": {"pw"}, "recovery": {"GEZD-GNBV-GY3T-QOJQ"}}
	const (
		began   = "alice|begin passkey|localhost|pw|123456|My phone"
		added   = "alice|add passkey|{}"
		removed = "alice|remove passkey|7|pw|GEZD-GNBV-GY3T-QOJQ"
	)
	tests := []struct {
		name       string
		givePath   string
		giveForm   url.Values
		giveErr    error
		wantCode   int
		wantChange string
		wantBody   string
	}{
		{name: "begun", givePath: "/begin", giveForm: begin, wantCode: http.StatusOK, wantChange: began, wantBody: `data-passkey-new="{&#34;challenge&#34;:&#34;x&#34;}"`},
		{name: "wrong password", givePath: "/begin", giveForm: begin, giveErr: panel.ErrWrongPassword, wantCode: http.StatusBadRequest, wantChange: began, wantBody: "Wrong password."},
		{name: "bad name", givePath: "/begin", giveForm: begin, giveErr: panel.ErrPasskeyName, wantCode: http.StatusBadRequest, wantChange: began, wantBody: "1 to 64 characters"},
		{name: "added", giveForm: add, wantCode: http.StatusOK, wantChange: added, wantBody: "Passkey added."},
		{name: "refused", giveForm: add, giveErr: cblauth.ErrBadPasskey, wantCode: http.StatusBadRequest, wantChange: added, wantBody: "was refused"},
		{name: "too late", giveForm: add, giveErr: panel.ErrPasskeyExpired, wantCode: http.StatusBadRequest, wantChange: added, wantBody: "took too long"},
		{name: "known", giveForm: add, giveErr: panel.ErrPasskeyKnown, wantCode: http.StatusConflict, wantChange: added, wantBody: "already added"},
		{name: "session ended", giveForm: add, giveErr: panel.ErrNoSession, wantCode: http.StatusUnauthorized, wantChange: added, wantBody: "log in again"},
		{name: "removed", givePath: "/remove", giveForm: remove, wantCode: http.StatusOK, wantChange: removed, wantBody: "Passkey removed."},
		{name: "gone", givePath: "/remove", giveForm: remove, giveErr: panel.ErrPasskeyNotFound, wantCode: http.StatusNotFound, wantChange: removed, wantBody: "already gone"},
		{name: "none selected", givePath: "/remove", giveForm: url.Values{"password": {"pw"}}, wantCode: http.StatusOK, wantChange: "alice|remove passkey|0|pw|"},
		{name: "broken", givePath: "/remove", giveForm: remove, giveErr: errors.New("on fire"), wantCode: http.StatusInternalServerError, wantChange: removed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{accountErr: tt.giveErr}
			rec, logs := request(handlerWith(a), "POST", "/account/passkeys"+tt.givePath, goodToken, tt.giveForm, nil)
			if rec.Code != tt.wantCode || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("%d %s; want %d and %q", rec.Code, rec.Body, tt.wantCode, tt.wantBody)
			}
			if got := strings.Join(a.changes, ","); got != tt.wantChange {
				t.Errorf("changes = %q, want %q", got, tt.wantChange)
			}
			if tt.giveErr != nil && strings.Contains(rec.Body.String(), "data-passkey-new") {
				t.Error("a refused change offers to create a passkey")
			}
			if errors.Is(tt.giveErr, cblauth.ErrBadPasskey) != strings.Contains(logs, "refused") {
				t.Errorf("log %q; want why a device's answer was refused", logs)
			}
		})
	}
	t.Run("without a session", func(t *testing.T) {
		a := &fakeAccounts{}
		for _, path := range []string{"", "/begin", "/remove"} {
			rec, _ := request(handlerWith(a), "POST", "/account/passkeys"+path, "", begin, nil)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" || len(a.changes) != 0 {
				t.Errorf("%s: %d with changes %v, want the login page and none", path, rec.Code, a.changes)
			}
		}
	})
	t.Run("at an address", func(t *testing.T) {
		a := &fakeAccounts{}
		if rec := atAddress(a, "POST", "/account/passkeys/begin", goodToken, begin); rec.Code != http.StatusNotFound || len(a.changes) != 0 {
			t.Errorf("%d with changes %v, want 404 and none", rec.Code, a.changes)
		}
	})
}

func TestAccountPage_Passkeys(t *testing.T) {
	a := &fakeAccounts{passkeys: []panel.Passkey{
		{ID: 3, Name: "<b>phone</b>", Added: time.Date(2026, 12, 24, 23, 0, 0, 0, time.UTC), LastUsed: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)},
		{ID: 5, Name: "key", Added: time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
	}}
	rec, _ := request(handlerWith(a), "GET", "/account", goodToken, nil, nil)
	body := untimed(rec.Body.String())
	for _, want := range []string{
		`value="3"`, "&lt;b&gt;phone&lt;/b&gt;", "added 2026-12-24, last used 2026-12-26",
		`value="5"`, "added 2026-12-25, last used never",
		`data-testid="add-passkey" hidden`, "works only at localhost", `src="/static/js/passkey.js"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("account page lacks %s", want)
		}
	}
	if strings.Contains(body, "data-passkey-new") || strings.Contains(body, "no-passkeys-here") {
		t.Error("account page offers a passkey nobody asked for, or none at all")
	}

	// By address, passkeys can still be removed.
	body = atAddress(a, "GET", "/account", goodToken, nil).Body.String()
	if !strings.Contains(body, "no-passkeys-here") || strings.Contains(body, "add-passkey") || !strings.Contains(body, `value="5"`) {
		t.Error("account page by address: want the passkeys, why none works there and no way to add one")
	}
	for host, want := range map[string]bool{"localhost": true, "address": false} {
		login, _ := request(handlerWith(a), "GET", "/login", "", nil, nil)
		if host == "address" {
			login = atAddress(a, "GET", "/login", "", nil)
		}
		if got := strings.Contains(login.Body.String(), `data-testid="passkey-login" hidden`); got != want {
			t.Errorf("login page by %s offers passkeys: %v, want %v", host, got, want)
		}
	}

	a.passkeysErr = errors.New("on fire")
	if rec, logs := request(handlerWith(a), "GET", "/account", goodToken, nil, nil); rec.Code != http.StatusInternalServerError || !strings.Contains(logs, "on fire") {
		t.Errorf("account page without its passkeys: %d, log %q; want 500 and the cause", rec.Code, logs)
	}
	// But new recovery codes are shown all the same: they can't be again.
	rec, logs := request(handlerWith(a), "POST", "/account/recovery", goodToken, url.Values{"password": {"pw"}}, nil)
	if !strings.Contains(rec.Body.String(), shownCodes[0]) || !strings.Contains(logs, "on fire") {
		t.Errorf("new recovery codes: %d, log %q; want the codes and the cause", rec.Code, logs)
	}
}

// TestPasskeyWithRealAccounts adds a passkey through the pages and logs in
// with it.
func TestPasskeyWithRealAccounts(t *testing.T) {
	a, password := realAccounts(t, "bob")
	h := handlerWith(a)
	rec, _ := request(h, "POST", "/login", "", url.Values{"username": {"bob"}, "password": {password}}, nil)
	token := rec.Result().Cookies()[0].Value

	rec, _ = request(h, "POST", "/account/passkeys/begin", token, url.Values{"password": {password}, "name": {"phone"}}, nil)
	options := regexp.MustCompile(`data-passkey-new="([^"]*)"`).FindStringSubmatch(rec.Body.String())
	if options == nil {
		t.Fatalf("no options for the passkey: %d %s", rec.Code, rec.Body)
	}
	device := authtest.New("http://localhost:8080")
	answer, err := device.Create(html.UnescapeString(options[1]))
	if err != nil {
		t.Fatal(err)
	}
	rec, _ = request(h, "POST", "/account/passkeys", token, url.Values{"answer": {string(answer)}}, nil)
	wantBody(t, rec.Body.String(), "Passkey added.")

	rec, _ = request(h, "POST", "/login/passkey/begin", "", url.Values{}, nil)
	if answer, err = device.Get(rec.Body.String()); err != nil {
		t.Fatal(err)
	}
	rec, logs := request(h, "POST", "/login/passkey", "", url.Values{"answer": {string(answer)}}, nil)
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) != 1 {
		t.Fatalf("passkey login: %d with cookies %v, log %q", rec.Code, cookies, logs)
	}
	if rec, _ := request(h, "GET", "/account", cookies[0].Value, nil, nil); !strings.Contains(rec.Body.String(), ">bob<") {
		t.Errorf("page after the passkey login: %d, want bob's", rec.Code)
	}
}
