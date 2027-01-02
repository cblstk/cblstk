package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// newPasswordPattern finds a generated password on the page.
var newPasswordPattern = regexp.MustCompile(`data-testid="new-password">([A-Z2-7]+)<`)

// The fake's user-management calls refuse non-admins, as the panel's do,
// and record the rest in changes as action|by|target.
func (f *fakeAccounts) manage(by panel.Actor, what ...string) error {
	if !by.Admin {
		return fmt.Errorf("%s: %w", what[0], panel.ErrForbidden)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, strings.Join(append(what[:1:1], append([]string{strconv.FormatInt(by.UserID, 10)}, what[1:]...)...), "|"))
	return f.adminErr
}

func (f *fakeAccounts) Users(_ context.Context, by panel.Actor) ([]panel.User, error) {
	if !by.Admin {
		return nil, panel.ErrForbidden
	}
	if f.users != nil {
		return f.users, nil
	}
	return []panel.User{alice, bob, carol, dave}, nil
}

func (f *fakeAccounts) CreateUser(_ context.Context, by panel.Actor, name string, admin bool) (panel.User, string, error) {
	if err := f.manage(by, "add", name, strconv.FormatBool(admin)); err != nil {
		return panel.User{}, "", err
	}
	return panel.User{ID: 9, Username: name, Admin: admin}, "GENERATEDPASSWORD", nil
}

func (f *fakeAccounts) ResetPassword(_ context.Context, by panel.Actor, id int64) (string, error) {
	if err := f.manage(by, "reset-password", strconv.FormatInt(id, 10)); err != nil {
		return "", err
	}
	return "RESETPASSWORD", nil
}

func (f *fakeAccounts) ResetTOTP(_ context.Context, by panel.Actor, id int64) error {
	return f.manage(by, "reset-totp", strconv.FormatInt(id, 10))
}

func (f *fakeAccounts) SetDisabled(_ context.Context, by panel.Actor, id int64, disabled bool) error {
	return f.manage(by, "disabled", strconv.FormatInt(id, 10), strconv.FormatBool(disabled))
}

func (f *fakeAccounts) SetAdmin(_ context.Context, by panel.Actor, id int64, admin bool) error {
	return f.manage(by, "admin", strconv.FormatInt(id, 10), strconv.FormatBool(admin))
}

func TestAdminUsersPage(t *testing.T) {
	rec, _ := request(handlerWith(&fakeAccounts{}), "GET", "/admin/users", goodToken, nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	if n := strings.Count(body, `data-testid="user-row"`); n != 4 {
		t.Errorf("%d user rows, want 4", n)
	}
	wantBody(t, body,
		"<title>Users - Cobblestack</title>",
		`action="/admin/users"`, `name="username"`, `name="admin"`,
		`action="/admin/users/2/disable"`, `action="/admin/users/2/reset-password"`, `action="/admin/users/2/make-admin"`,
		`action="/admin/users/3/reset-totp"`,
	)
	if strings.Contains(body, "admin-notice") || strings.Contains(body, "admin-error") {
		t.Error("the plain list shows a notice or an error")
	}
	for _, own := range []string{`action="/admin/users/1/disable"`, `action="/admin/users/1/remove-admin"`} {
		if strings.Contains(body, own) {
			t.Errorf("alice is offered %s on her own account", own)
		}
	}
	if strings.Contains(body, `action="/admin/users/2/reset-totp"`) {
		t.Error("bob, without two-factor login, is offered a TOTP reset")
	}
}

// TestAddUser_Refused checks that a user who can't be added comes back as typed, and
// that the form is empty once one was added.
func TestAddUser_Refused(t *testing.T) {
	for _, tt := range []struct {
		err   error
		name  string
		admin bool
	}{
		{err: panel.ErrUsernameTaken, name: "<dave>", admin: true},
		{err: nil, name: "", admin: false},
	} {
		rec, _ := request(handlerWith(&fakeAccounts{adminErr: tt.err}), "POST", "/admin/users", goodToken, url.Values{"username": {"<dave>"}, "admin": {"on"}}, nil)
		doc := parse(t, rec.Body)
		name := find(doc, func(n *html.Node) bool { return attr(n, "name") == "username" })[0]
		admin := find(doc, func(n *html.Node) bool { return attr(n, "name") == "admin" })[0]
		if attr(name, "value") != tt.name || hasAttr(admin, "checked") != tt.admin {
			t.Errorf("after %v: the form has %q, admin %t; want %q, %t", tt.err, attr(name, "value"), hasAttr(admin, "checked"), tt.name, tt.admin)
		}
	}
}

// TestAdminActions checks each change: what reaches the panel, as whom,
// the status and what the page then says.
func TestAdminActions(t *testing.T) {
	tests := []struct {
		name       string
		givePath   string
		giveForm   url.Values
		giveErr    error
		wantCode   int
		wantChange string // "" for none
		wantBody   string
	}{
		{
			name: "create", givePath: "/admin/users", giveForm: url.Values{"username": {"dave"}},
			wantCode: http.StatusOK, wantChange: "add|1|dave|false",
			wantBody: `Added dave. Their password, shown only now: <code data-testid="new-password">GENERATEDPASSWORD</code>`,
		},
		{
			name: "create an admin", givePath: "/admin/users", giveForm: url.Values{"username": {"dave"}, "admin": {"on"}},
			wantCode: http.StatusOK, wantChange: "add|1|dave|true", wantBody: "GENERATEDPASSWORD",
		},
		{
			name: "create with a bad name", givePath: "/admin/users", giveForm: url.Values{"username": {"Bad Name"}},
			giveErr: fmt.Errorf("add user: %w", panel.ErrInvalidUsername), wantCode: http.StatusBadRequest,
			wantChange: "add|1|Bad Name|false", wantBody: "Use 1 to 32 of a-z, 0-9, _, . and -, starting with a letter or digit.",
		},
		{
			name: "create a taken name", givePath: "/admin/users", giveForm: url.Values{"username": {"bob"}},
			giveErr: fmt.Errorf("add user: %w", panel.ErrUsernameTaken), wantCode: http.StatusConflict,
			wantChange: "add|1|bob|false", wantBody: "That username is taken.",
		},
		{
			name: "disable", givePath: "/admin/users/2/disable", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "disabled|1|2|true", wantBody: "Disabled bob and ended their sessions.",
		},
		{
			name: "enable", givePath: "/admin/users/2/enable", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "disabled|1|2|false", wantBody: "Enabled bob.",
		},
		{
			name: "reset password", givePath: "/admin/users/2/reset-password", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "reset-password|1|2",
			wantBody: `New password for bob, shown only now: <code data-testid="new-password">RESETPASSWORD</code>`,
		},
		{
			name: "reset TOTP", givePath: "/admin/users/3/reset-totp", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "reset-totp|1|3",
			wantBody: "Turned two-factor login off for carol and ended their sessions. Any passkeys and linked accounts still work: Reset password removes them.",
		},
		{
			name: "make admin", givePath: "/admin/users/2/make-admin", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "admin|1|2|true", wantBody: "bob is now an admin.",
		},
		{
			name: "remove admin", givePath: "/admin/users/2/remove-admin", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "admin|1|2|false", wantBody: "bob is no longer an admin and their sessions have ended.",
		},
		{
			name: "user gone from the list", givePath: "/admin/users/7/enable", giveForm: url.Values{},
			wantCode: http.StatusOK, wantChange: "disabled|1|7|false", wantBody: "Enabled the user.",
		},
		{
			name: "own account", givePath: "/admin/users/1/disable", giveForm: url.Values{},
			giveErr: fmt.Errorf("user disable of user 1: %w", panel.ErrSelf), wantCode: http.StatusBadRequest,
			wantChange: "disabled|1|1|true", wantBody: "Admins cannot disable themselves or remove their own admin role.",
		},
		{
			name: "last admin", givePath: "/admin/users/2/remove-admin", giveForm: url.Values{},
			giveErr: fmt.Errorf("admin revoke of user 2: %w", panel.ErrLastAdmin), wantCode: http.StatusConflict,
			wantChange: "admin|1|2|false", wantBody: "The panel needs at least one enabled admin.",
		},
		{
			name: "unknown user", givePath: "/admin/users/99/disable", giveForm: url.Values{},
			giveErr: fmt.Errorf("user disable of user 99: %w", panel.ErrUserNotFound), wantCode: http.StatusNotFound,
			wantChange: "disabled|1|99|true", wantBody: "not found",
		},
		{
			name: "panel failure", givePath: "/admin/users/2/reset-totp", giveForm: url.Values{},
			giveErr: errors.New("database on fire"), wantCode: http.StatusInternalServerError,
			wantChange: "reset-totp|1|2", wantBody: "internal error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{adminErr: tt.giveErr}
			rec, logs := request(handlerWith(a), "POST", tt.givePath, goodToken, tt.giveForm, nil)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			if got := strings.Join(a.changes, ","); got != tt.wantChange {
				t.Errorf("changes = %q, want %q", got, tt.wantChange)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body lacks %q", tt.wantBody)
			}
			if strings.Contains(body, "fire") || (tt.wantCode == http.StatusInternalServerError) != strings.Contains(logs, "fire") {
				t.Errorf("body %q, logs %q; want the cause in the log only", body, logs)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestAdminPages_Refused(t *testing.T) {
	for _, tt := range []struct {
		name, token, method, path string
		wantCode                  int
	}{
		{name: "list as a non-admin", token: bobToken, method: "GET", path: "/admin/users", wantCode: http.StatusForbidden},
		{name: "create as a non-admin", token: bobToken, method: "POST", path: "/admin/users", wantCode: http.StatusForbidden},
		{name: "change as a non-admin", token: bobToken, method: "POST", path: "/admin/users/1/make-admin", wantCode: http.StatusForbidden},
		{name: "no session", token: "", method: "GET", path: "/admin/users", wantCode: http.StatusSeeOther},
		{name: "unknown action", token: goodToken, method: "POST", path: "/admin/users/2/delete", wantCode: http.StatusNotFound},
		{name: "bad id", token: goodToken, method: "POST", path: "/admin/users/x/disable", wantCode: http.StatusNotFound},
		{name: "zero id", token: goodToken, method: "POST", path: "/admin/users/0/disable", wantCode: http.StatusNotFound},
		{name: "GET an action", token: goodToken, method: "GET", path: "/admin/users/2/disable", wantCode: http.StatusMethodNotAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{}
			rec, logs := request(handlerWith(a), tt.method, tt.path, tt.token, url.Values{}, nil)
			if rec.Code != tt.wantCode || len(a.changes) != 0 {
				t.Errorf("status %d, changes %v; want %d and none", rec.Code, a.changes, tt.wantCode)
			}
			if strings.Contains(rec.Body.String(), "user-row") || logs != "" {
				t.Errorf("body %q, logs %q; want a bare refusal", rec.Body.String(), logs)
			}
		})
	}
	big := url.Values{"username": {strings.Repeat("x", maxForm)}}
	a := &fakeAccounts{}
	if rec, _ := request(handlerWith(a), "POST", "/admin/users", goodToken, big, nil); rec.Code != http.StatusBadRequest || len(a.changes) != 0 {
		t.Errorf("oversized form: %d, changes %v; want 400 and none", rec.Code, a.changes)
	}
}

// TestAdminWithRealAccounts runs the admin pages against the real panel
// accounts: an admin adds a user who logs in with the password shown, the
// user cannot reach the admin pages, and disabling them ends their session.
func TestAdminWithRealAccounts(t *testing.T) {
	a, rootPassword := realAccounts(t, "root")
	if err := a.SetAdmin(t.Context(), panel.CLI, 1, true); err != nil {
		t.Fatal(err)
	}
	h := handlerWith(a)
	login := func(name, password string) string {
		t.Helper()
		rec, _ := request(h, "POST", "/login", "", url.Values{"username": {name}, "password": {password}}, nil)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("login %s: %d", name, rec.Code)
		}
		return rec.Result().Cookies()[0].Value
	}
	root := login("root", rootPassword)

	rec, _ := request(h, "POST", "/admin/users", root, url.Values{"username": {"dave"}}, nil)
	shown := newPasswordPattern.FindStringSubmatch(rec.Body.String())
	if rec.Code != http.StatusOK || shown == nil {
		t.Fatalf("add dave: %d, no password shown", rec.Code)
	}
	dave := login("dave", shown[1])
	if rec, _ := request(h, "GET", "/admin/users", dave, nil, nil); rec.Code != http.StatusForbidden {
		t.Errorf("dave on the admin page: %d, want 403", rec.Code)
	}
	if rec, _ := request(h, "POST", "/admin/users/2/disable", root, url.Values{}, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable dave: %d", rec.Code)
	}
	if rec, _ := request(h, "GET", "/", dave, nil, nil); rec.Code != http.StatusSeeOther {
		t.Errorf("dave's session after the disable: %d, want the login redirect", rec.Code)
	}
}
