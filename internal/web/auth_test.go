package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// goodToken is alice's session token, bobToken bob's and carolToken
// carol's, daveToken dave's; brokenToken makes the session lookup fail.
const (
	goodToken   = "good-token"
	bobToken    = "bob-token"
	carolToken  = "carol-token"
	daveToken   = "dave-token"
	brokenToken = "broken-token"
)

var (
	alice = panel.User{ID: 1, Username: "alice", Admin: true}
	bob   = panel.User{ID: 2, Username: "bob"}
	carol = panel.User{ID: 3, Username: "carol", TOTP: true}
	dave  = panel.User{ID: 4, Username: "dave", NoPassword: true}
)

// fakeAccounts logs alice in with "right password" and knows her session
// and bob's.
type fakeAccounts struct {
	noUsers      bool
	loginErr     error // returned by Login when set
	accountErr   error // returned by every account change when set
	adminErr     error // returned by every user-management call when set
	codesLeft    int   // recovery codes every user has left
	codesLeftErr error // returned by RecoveryCodesLeft when set
	passkeys     []panel.Passkey
	passkeysErr  error // returned by Passkeys when set
	links        []panel.ProviderLink
	providersErr error // returned by the lists of login providers when set
	grants       []panel.Grant
	users        []panel.User // what Users returns; nil for alice, bob, carol and dave
	grantsErr    error        // returned by Roles when set
	roleErr      error        // returned by GrantRole and RevokeRole when set
	ended        atomic.Bool  // every session has ended, as after a logout

	mu      sync.Mutex
	logins  []string // username|code|clientIP of every attempt
	logouts []panel.Session
	changes []string // each account change and what it was given, joined by |
}

func (f *fakeAccounts) Login(_ context.Context, username, password, code, clientIP string) (string, panel.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logins = append(f.logins, username+"|"+code+"|"+clientIP)
	if f.loginErr != nil {
		return "", panel.Session{}, f.loginErr
	}
	if username != "alice" || password != "right password" {
		return "", panel.Session{}, panel.ErrBadLogin
	}
	return goodToken, panel.Session{User: alice}, nil
}

func (f *fakeAccounts) Session(_ context.Context, token string) (panel.Session, error) {
	switch {
	case f.ended.Load():
		return panel.Session{}, panel.ErrNoSession
	case token == goodToken:
		return panel.Session{User: alice}, nil
	case token == bobToken:
		return panel.Session{User: bob}, nil
	case token == carolToken:
		return panel.Session{User: carol}, nil
	case token == daveToken:
		return panel.Session{User: dave}, nil
	case token == brokenToken:
		return panel.Session{}, errors.New("database on fire")
	}
	return panel.Session{}, panel.ErrNoSession
}

func (f *fakeAccounts) Logout(_ context.Context, s panel.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logouts = append(f.logouts, s)
	return nil
}

func (f *fakeAccounts) HasUsers(context.Context) (bool, error) { return !f.noUsers, nil }

// request sends a request to h as the panel's own page would, with the
// session cookie token if it is not empty, and returns the response and
// what was logged.
func request(h func(*slog.Logger) http.Handler, method, target, token string, form url.Values, header http.Header) (*httptest.ResponseRecorder, string) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	req.Host = "localhost:8080"
	req.RemoteAddr = "192.0.2.7:51000"
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	var logs strings.Builder
	rec := httptest.NewRecorder()
	h(slog.New(slog.NewTextHandler(&logs, nil))).ServeHTTP(rec, req)
	return rec, logs.String()
}

func handlerWith(a Accounts) func(*slog.Logger) http.Handler {
	return func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, demoPanel(), a, log) }
}

func TestRequiresLogin(t *testing.T) {
	tests := []struct {
		name         string
		giveMethod   string
		giveTarget   string
		giveToken    string
		giveHeader   http.Header
		wantStatus   int
		wantLocation string // Location, or HX-Redirect for htmx
	}{
		{name: "page", giveMethod: "GET", giveTarget: "/", wantStatus: http.StatusSeeOther, wantLocation: "/login?next=%2F"},
		{name: "page with a query", giveMethod: "GET", giveTarget: "/servers/1?tab=log", wantStatus: http.StatusSeeOther, wantLocation: "/login?next=%2Fservers%2F1%3Ftab%3Dlog"},
		{name: "unknown session", giveMethod: "GET", giveTarget: "/servers/1", giveToken: "stale", wantStatus: http.StatusSeeOther, wantLocation: "/login?next=%2Fservers%2F1"},
		{name: "form post", giveMethod: "POST", giveTarget: "/servers/1/start", wantStatus: http.StatusSeeOther, wantLocation: "/login"},
		{name: "htmx", giveMethod: "GET", giveTarget: "/servers/1/state", giveHeader: http.Header{"Hx-Request": {"true"}}, wantStatus: http.StatusUnauthorized, wantLocation: "/login"},
		{name: "websocket", giveMethod: "GET", giveTarget: "/servers/1/console", giveHeader: http.Header{"Upgrade": {"websocket"}}, wantStatus: http.StatusUnauthorized},
		{name: "logout", giveMethod: "POST", giveTarget: "/logout", wantStatus: http.StatusSeeOther, wantLocation: "/login"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			rec, _ := request(func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, &fakeAccounts{}, log) },
				tt.giveMethod, tt.giveTarget, tt.giveToken, nil, tt.giveHeader)
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			got := rec.Header().Get("Location") + rec.Header().Get("HX-Redirect")
			if got != tt.wantLocation {
				t.Errorf("redirect = %q, want %q", got, tt.wantLocation)
			}
			if len(p.started) != 0 {
				t.Error("an action ran without a session")
			}
		})
	}
}

func TestPublicRoutes(t *testing.T) {
	for _, target := range []string{"/login", "/static/css/cblstk.css", "/static/logo.svg"} {
		if rec, _ := request(handlerWith(&fakeAccounts{}), "GET", target, "", nil, nil); rec.Code != http.StatusOK {
			t.Errorf("GET %s without a session: %d, want 200", target, rec.Code)
		}
	}
}

func TestSessionLookupFailure(t *testing.T) {
	rec, logs := request(handlerWith(&fakeAccounts{}), "GET", "/", brokenToken, nil, nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") {
		t.Errorf("status %d, body %q; want 500 without the cause", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs, "database on fire") {
		t.Errorf("the cause is not logged: %q", logs)
	}
}

func TestLoginPage(t *testing.T) {
	rec, _ := request(handlerWith(&fakeAccounts{}), "GET", "/login?next=%2Fservers%2F1", "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	wantBody(t, rec.Body.String(), `action="/login"`, `name="username"`, `type="password"`, `name="code"`,
		"Lost your phone?", `name="recovery"`,
		`name="next" value="/servers/1"`, "<title>Log in - Cobblestack</title>")
	if strings.Contains(rec.Body.String(), "cblstk user add") || strings.Contains(rec.Body.String(), `action="/logout"`) {
		t.Error("the login page shows the no-users hint or a logout button")
	}

	rec, _ = request(handlerWith(&fakeAccounts{noUsers: true}), "GET", "/login", "", nil, nil)
	wantBody(t, rec.Body.String(), `data-testid="no-users"`, "cblstk user add -name")

	rec, _ = request(handlerWith(&fakeAccounts{}), "GET", "/login?next=%2Fservers%2F2", goodToken, nil, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/servers/2" {
		t.Errorf("logged in: %d to %q, want 303 to /servers/2", rec.Code, rec.Header().Get("Location"))
	}
}

// TestLoginPage_Name checks that the name and how to say it are above the form, which is
// in a box, and that no other page has them.
func TestLoginPage_Name(t *testing.T) {
	const say = "/ˈkɒb.əl.stæk/"
	rec, _ := serveAs("", wholePanel(), http.MethodGet, "/login", false)
	body := rec.Body.String()
	name := find(parse(t, strings.NewReader(body)), func(n *html.Node) bool { return n.Data == "h1" })
	if len(name) != 1 || spoken(name[0]) != "cblstk [cobblestack]" || strings.Count(body, say) != 1 {
		t.Errorf("the login page is called %q, and says %s %d times", spoken(name[0]), say, strings.Count(body, say))
	}
	if got := boxes(t, strings.NewReader(body)); !slices.Equal(got, []string{"Log in"}) {
		t.Errorf("boxes %q, want the form in one", got)
	}
	rec, _ = serve(wholePanel(), http.MethodGet, "/", false)
	if strings.Contains(rec.Body.String(), say) {
		t.Error("the start page says it too")
	}
}

func TestLoginPost(t *testing.T) {
	tests := []struct {
		name         string
		giveForm     url.Values
		giveErr      error
		wantStatus   int
		wantLocation string
		wantCookie   bool
		wantBody     string
	}{
		{
			name:       "right password",
			giveForm:   url.Values{"username": {"alice"}, "password": {"right password"}, "next": {"/servers/1"}},
			wantStatus: http.StatusSeeOther, wantLocation: "/servers/1", wantCookie: true,
		},
		{
			name:       "foreign next",
			giveForm:   url.Values{"username": {"alice"}, "password": {"right password"}, "next": {"https://evil.example/"}},
			wantStatus: http.StatusSeeOther, wantLocation: "/", wantCookie: true,
		},
		{
			name:       "wrong password",
			giveForm:   url.Values{"username": {"alice"}, "password": {"wrong"}, "next": {"/servers/1"}},
			wantStatus: http.StatusUnauthorized, wantBody: "Wrong username, password or code",
		},
		{
			name:     "too many attempts",
			giveForm: url.Values{"username": {"alice"}, "password": {"right password"}},
			giveErr:  panel.ErrTooManyAttempts, wantStatus: http.StatusTooManyRequests, wantBody: "try again in a few minutes",
		},
		{
			name:     "panel failure",
			giveForm: url.Values{"username": {"alice"}, "password": {"right password"}},
			giveErr:  errors.New("database on fire"), wantStatus: http.StatusInternalServerError, wantBody: "internal error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{loginErr: tt.giveErr}
			rec, _ := request(handlerWith(a), "POST", "/login", "", tt.giveForm, nil)
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Header().Get("Location"); got != tt.wantLocation {
				t.Errorf("Location = %q, want %q", got, tt.wantLocation)
			}
			cookies := rec.Result().Cookies()
			if tt.wantCookie != (len(cookies) == 1 && cookies[0].Value == goodToken) {
				t.Errorf("cookies = %v, want the session cookie %v", cookies, tt.wantCookie)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) || strings.Contains(rec.Body.String(), "fire") {
				t.Errorf("body = %q, want %q and no internal cause", rec.Body.String(), tt.wantBody)
			}
			if len(a.logins) != 1 || a.logins[0] != "alice||192.0.2.7" {
				t.Errorf("Login calls = %q, want one for alice from 192.0.2.7", a.logins)
			}
		})
	}
}

func TestLoginPost_KeepsTheForm(t *testing.T) {
	form := url.Values{"username": {"alice"}, "password": {"wrong"}, "code": {"123456"}, "next": {"/servers/1"}}
	rec, _ := request(handlerWith(&fakeAccounts{}), "POST", "/login", "", form, nil)
	body := rec.Body.String()
	wantBody(t, body, `value="alice"`, `name="next" value="/servers/1"`, `role="alert"`)
	if strings.Contains(body, "wrong") || strings.Contains(body, "123456") {
		t.Error("the failed form echoes the password or the code")
	}
}

// TestLoginPost_Recovery checks which of the two code fields counts, and that
// a failed login shows the recovery field again, without what was typed.
func TestLoginPost_Recovery(t *testing.T) {
	tests := []struct {
		name         string
		giveCode     string
		giveRecovery string
		want         string
	}{
		{name: "a recovery code", giveRecovery: "GEZD-GNBV-GY3T-QOJQ", want: "GEZD-GNBV-GY3T-QOJQ"},
		{name: "both", giveCode: "123456", giveRecovery: "GEZD-GNBV-GY3T-QOJQ", want: "GEZD-GNBV-GY3T-QOJQ"},
		{name: "only spaces", giveCode: "123456", giveRecovery: "  ", want: "123456"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{}
			form := url.Values{"username": {"alice"}, "password": {"wrong"}, "code": {tt.giveCode}, "recovery": {tt.giveRecovery}}
			rec, _ := request(handlerWith(a), "POST", "/login", "", form, nil)
			if want := "alice|" + tt.want + "|192.0.2.7"; len(a.logins) != 1 || a.logins[0] != want {
				t.Errorf("Login calls = %q, want %q", a.logins, want)
			}
			body := rec.Body.String()
			if got, want := strings.Contains(body, "<details open"), tt.want != tt.giveCode; got != want {
				t.Errorf("the recovery field is open: %v, want %v", got, want)
			}
			if strings.Contains(body, "GEZD") {
				t.Error("the failed form echoes the recovery code")
			}
		})
	}
}

func TestLoginPost_Limits(t *testing.T) {
	big := url.Values{"username": {"alice"}, "password": {strings.Repeat("x", maxLoginForm)}}
	a := &fakeAccounts{}
	if rec, _ := request(handlerWith(a), "POST", "/login", "", big, nil); rec.Code != http.StatusBadRequest || len(a.logins) != 0 {
		t.Errorf("an oversized form: %d with %d logins, want 400 and none", rec.Code, len(a.logins))
	}
}

func TestSessionCookie(t *testing.T) {
	form := url.Values{"username": {"alice"}, "password": {"right password"}}
	rec, _ := request(handlerWith(&fakeAccounts{}), "POST", "/login", "", form, nil)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v, want one", cookies)
	}
	c := cookies[0]
	if c.Name != "cblstk_session" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" ||
		c.MaxAge != int(panel.SessionMaxAge.Seconds()) || c.Secure {
		t.Errorf("cookie = %+v, want cblstk_session, HttpOnly, SameSite=Lax, Path=/, Max-Age of a session, not Secure on plain HTTP", c)
	}
}

func TestLogout(t *testing.T) {
	a := &fakeAccounts{}
	rec, _ := request(handlerWith(a), "POST", "/logout", goodToken, url.Values{}, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("logout: %d to %q, want 303 to /login", rec.Code, rec.Header().Get("Location"))
	}
	if len(a.logouts) != 1 || a.logouts[0].User != alice {
		t.Errorf("Logout calls = %v, want alice's session", a.logouts)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookie || cookies[0].MaxAge >= 0 {
		t.Errorf("cookies = %v, want the session cookie cleared", cookies)
	}
}

func TestNavigationShowsUser(t *testing.T) {
	rec, _ := request(handlerWith(&fakeAccounts{}), "GET", "/", goodToken, nil, nil)
	wantBody(t, rec.Body.String(), `data-testid="account"`, ">alice<", `action="/logout"`)
}

func TestLocalPath(t *testing.T) {
	tests := []struct {
		give string
		want string
	}{
		{give: "/servers/1", want: "/servers/1"},
		{give: "/servers/1?tab=log", want: "/servers/1?tab=log"},
		{give: "", want: "/"},
		{give: "servers/1", want: "/"},
		{give: "//evil.example/", want: "/"},
		{give: "/\\evil.example/", want: "/"},
		{give: "https://evil.example/", want: "/"},
		{give: "/%2F%2Fevil.example", want: "/%2F%2Fevil.example"},
		{give: "/ok\n", want: "/"},
		{give: "/login", want: "/"},
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			if got := localPath(tt.give); got != tt.want {
				t.Errorf("localPath(%q) = %q, want %q", tt.give, got, tt.want)
			}
		})
	}
}

// TestWebNeverActsAsCLI checks that no web code uses panel.CLI: every
// actor the web passes to the panel comes from the request's session.
func TestWebNeverActsAsCLI(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "CLI" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "panel" {
					t.Errorf("%s uses panel.CLI", fset.Position(sel.Pos()))
				}
			}
			return true
		})
	}
}

// TestLoginWithRealAccounts runs a login, a page and a logout through the
// real panel accounts.
func TestLoginWithRealAccounts(t *testing.T) {
	a, password := realAccounts(t, "bob")
	h := handlerWith(a)

	rec, _ := request(h, "POST", "/login", "", url.Values{"username": {"bob"}, "password": {password}}, nil)
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) != 1 {
		t.Fatalf("login: %d with cookies %v", rec.Code, cookies)
	}
	token := cookies[0].Value
	if rec, _ := request(h, "GET", "/", token, nil, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ">bob<") {
		t.Errorf("page after login: %d", rec.Code)
	}
	request(h, "POST", "/logout", token, url.Values{}, nil)
	if rec, _ := request(h, "GET", "/", token, nil, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("page after logout: %d, want a redirect to the login page", rec.Code)
	}
}

// realAccounts returns the panel's accounts on a fresh database with one
// user, name, and that user's password.
func realAccounts(t *testing.T, name string) (*panel.Accounts, string) {
	t.Helper()
	return realAccountsOn(t, realDB(t), name)
}

// realDB is a fresh database, closed when the test ends.
func realDB(t *testing.T) *sql.DB {
	t.Helper()
	database, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// realAccountsOn is realAccounts on database.
func realAccountsOn(t *testing.T, database *sql.DB, name string) (*panel.Accounts, string) {
	t.Helper()
	a, err := panel.NewAccounts(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	_, password, err := a.CreateUser(t.Context(), panel.CLI, name, false)
	if err != nil {
		t.Fatal(err)
	}
	return a, password
}

// TestRecoveryCodeWithRealAccounts turns two-factor login on through the
// pages, then logs in with a recovery code from the page, once.
func TestRecoveryCodeWithRealAccounts(t *testing.T) {
	a, password := realAccounts(t, "bob")
	h := handlerWith(a)
	login := func(recovery string) *httptest.ResponseRecorder {
		rec, _ := request(h, "POST", "/login", "", url.Values{"username": {"bob"}, "password": {password}, "recovery": {recovery}}, nil)
		return rec
	}
	token := login("").Result().Cookies()[0].Value
	page, _ := request(h, "GET", "/account", token, nil, nil)
	key := setUpKey(t, page.Body.String(), "bob")
	form := url.Values{"password": {password}, "secret": {key}, "code": {totpCode(t, key)}}
	rec, _ := request(h, "POST", "/account/totp/on", token, form, nil)
	codes := regexp.MustCompile(`<li><code>([A-Z2-7-]{19})</code></li>`).FindAllStringSubmatch(rec.Body.String(), -1)
	if rec.Code != http.StatusOK || len(codes) != 10 {
		t.Fatalf("turning two-factor login on: %d with %d codes, want 10", rec.Code, len(codes))
	}
	for _, tt := range []struct {
		name, code string
		want       int
	}{
		{name: "no code", want: http.StatusUnauthorized},
		{name: "a recovery code", code: codes[3][1], want: http.StatusSeeOther},
		{name: "the same again", code: codes[3][1], want: http.StatusUnauthorized},
	} {
		if rec := login(tt.code); rec.Code != tt.want {
			t.Errorf("login with %s: %d, want %d", tt.name, rec.Code, tt.want)
		}
	}
	page, _ = request(h, "GET", "/account", token, nil, nil)
	wantBody(t, page.Body.String(), `data-testid="recovery-left">9<`)
}

// totpCode is what an authenticator app shows for key now (RFC 6238).
func totpCode(t *testing.T, key string) string {
	t.Helper()
	raw, err := base32.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, raw)
	_ = binary.Write(mac, binary.BigEndian, time.Now().Unix()/30)
	sum := mac.Sum(nil)
	at := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[at:at+4])&0x7fffffff)%1000000)
}
