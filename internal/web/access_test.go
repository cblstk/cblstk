package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// The fake's role calls decide nothing: Roles returns grants, and
// GrantRole and RevokeRole record the change in changes as
// action|by|server|username[|role] and return roleErr.
func (f *fakeAccounts) Roles(context.Context, panel.Actor, int64) ([]panel.Grant, error) {
	return f.grants, f.grantsErr
}

func (f *fakeAccounts) GrantRole(_ context.Context, by panel.Actor, id int64, username string, role panel.Role) error {
	return f.changeRole("grant", by, id, username, string(role))
}

func (f *fakeAccounts) RevokeRole(_ context.Context, by panel.Actor, id int64, username string) error {
	return f.changeRole("revoke", by, id, username)
}

func (f *fakeAccounts) changeRole(action string, by panel.Actor, id int64, what ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, strings.Join(append([]string{action, strconv.FormatInt(by.UserID, 10), strconv.FormatInt(id, 10)}, what...), "|"))
	return f.roleErr
}

// accessHandler serves demoPanel, where bob has role on server 1, with a.
func accessHandler(role panel.Role, a Accounts) func(*slog.Logger) http.Handler {
	return func(log *slog.Logger) http.Handler {
		p := demoPanel()
		p.servers[0].Role = role
		return NewHandler(Site{Port: "8080"}, p, a, log)
	}
}

// bobOwnsCarolViews is server 1's roles in the access tests.
var bobOwnsCarolViews = []panel.Grant{{Username: "bob", Role: panel.RoleOwner}, {Username: "carol", Role: panel.RoleViewer}}

func TestAccessSection_ByRole(t *testing.T) {
	tests := []struct {
		name        string
		giveToken   string
		giveRole    panel.Role
		wantSection bool
		wantOwner   bool     // owner is offered in the grant form
		wantRevoke  []string // the users whose role may be revoked
	}{
		{name: "admin", giveToken: goodToken, wantSection: true, wantOwner: true, wantRevoke: []string{"bob", "carol"}},
		{name: "owner", giveToken: bobToken, giveRole: panel.RoleOwner, wantSection: true, wantRevoke: []string{"carol"}},
		{name: "operator", giveToken: bobToken, giveRole: panel.RoleOperator},
		{name: "viewer", giveToken: bobToken, giveRole: panel.RoleViewer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := request(accessHandler(tt.giveRole, &fakeAccounts{grants: bobOwnsCarolViews}), "GET", "/servers/1", tt.giveToken, nil, nil)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d, want 200", rec.Code)
			}
			if got := strings.Contains(body, `data-testid="access"`); got != tt.wantSection {
				t.Fatalf("access section shown = %v, want %v", got, tt.wantSection)
			}
			if !tt.wantSection {
				return
			}
			wantBody(t, body,
				`action="/servers/1/access/grant"`, `name="username"`, `name="role"`,
				`<option value="viewer">viewer</option>`, `<option value="operator">operator</option>`,
			)
			if got := rows(t, body); !slices.Contains(got, "bob owner") || !slices.Contains(got, "carol viewer") {
				t.Errorf("listed %q, want bob as owner and carol as viewer", got)
			}
			if got := strings.Contains(body, `<option value="owner">`); got != tt.wantOwner {
				t.Errorf("owner offered = %v, want %v", got, tt.wantOwner)
			}
			if got := strings.Count(body, `action="/servers/1/access/revoke"`); got != len(tt.wantRevoke) {
				t.Errorf("%d revoke buttons, want %d", got, len(tt.wantRevoke))
			}
			for _, name := range tt.wantRevoke {
				wantBody(t, body, `name="username" value="`+name+`"`)
			}
		})
	}
}

func TestAccessSection_NoGrants(t *testing.T) {
	rec, _ := request(accessHandler("", &fakeAccounts{}), "GET", "/servers/1", goodToken, nil, nil)
	wantBody(t, rec.Body.String(), `data-testid="no-grants"`)
}

// TestAccessChanges checks each grant and revoke: what reaches the panel,
// as whom, the status and what the page then says.
func TestAccessChanges(t *testing.T) {
	tests := []struct {
		name       string
		giveToken  string
		givePath   string
		giveForm   url.Values
		giveErr    error
		wantCode   int
		wantChange string
		wantBody   string // "" for a bare refusal, without the page
	}{
		{
			name: "grant", giveToken: goodToken, givePath: "/servers/1/access/grant",
			giveForm: url.Values{"username": {"dave"}, "role": {"operator"}},
			wantCode: http.StatusOK, wantChange: "grant|1|1|dave|operator", wantBody: "dave is now operator here.",
		},
		{
			name: "revoke", giveToken: bobToken, givePath: "/servers/1/access/revoke",
			giveForm: url.Values{"username": {"carol"}},
			wantCode: http.StatusOK, wantChange: "revoke|2|1|carol", wantBody: "carol no longer has a role here.",
		},
		{
			name: "owner rule", giveToken: bobToken, givePath: "/servers/1/access/grant",
			giveForm: url.Values{"username": {"dave"}, "role": {"owner"}},
			giveErr:  fmt.Errorf("grant owner: %w", panel.ErrOwnerRole),
			wantCode: http.StatusForbidden, wantChange: "grant|2|1|dave|owner",
			wantBody: "Only an admin can grant, change or revoke the owner role.",
		},
		{
			name: "unknown user", giveToken: goodToken, givePath: "/servers/1/access/revoke",
			giveForm: url.Values{"username": {"nobody"}},
			giveErr:  fmt.Errorf("revoke: %w", panel.ErrUserNotFound),
			wantCode: http.StatusNotFound, wantChange: "revoke|1|1|nobody", wantBody: "No user has that name.",
		},
		{
			name: "invalid role", giveToken: goodToken, givePath: "/servers/1/access/grant",
			giveForm: url.Values{"username": {"dave"}, "role": {"admin"}},
			giveErr:  fmt.Errorf("grant: %w", panel.ErrInvalidRole),
			wantCode: http.StatusBadRequest, wantChange: "grant|1|1|dave|admin", wantBody: "Pick viewer, operator or owner.",
		},
		{
			name: "not an owner", giveToken: bobToken, givePath: "/servers/1/access/grant",
			giveForm: url.Values{"username": {"dave"}, "role": {"viewer"}},
			giveErr:  fmt.Errorf("grant: %w", panel.ErrForbidden),
			wantCode: http.StatusForbidden, wantChange: "grant|2|1|dave|viewer",
		},
		{
			name: "invalid role from a viewer", giveToken: bobToken, givePath: "/servers/1/access/grant",
			giveForm: url.Values{"username": {"dave"}, "role": {"admin"}},
			giveErr:  fmt.Errorf("grant: %w", panel.ErrForbidden),
			wantCode: http.StatusForbidden, wantChange: "grant|2|1|dave|admin",
		},
		{
			name: "no role", giveToken: bobToken, givePath: "/servers/1/access/revoke",
			giveForm: url.Values{"username": {"carol"}},
			giveErr:  fmt.Errorf("revoke: %w", panel.ErrNotFound),
			wantCode: http.StatusNotFound, wantChange: "revoke|2|1|carol",
		},
		{
			name: "panel failure", giveToken: goodToken, givePath: "/servers/1/access/revoke",
			giveForm: url.Values{"username": {"carol"}}, giveErr: errors.New("database on fire"),
			wantCode: http.StatusInternalServerError, wantChange: "revoke|1|1|carol",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{grants: bobOwnsCarolViews, roleErr: tt.giveErr}
			rec, logs := request(accessHandler(panel.RoleOwner, a), "POST", tt.givePath, tt.giveToken, tt.giveForm, nil)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			if got := strings.Join(a.changes, ","); got != tt.wantChange {
				t.Errorf("changes = %q, want %q", got, tt.wantChange)
			}
			body := rec.Body.String()
			if page := strings.Contains(body, `data-testid="access"`); page != (tt.wantBody != "") {
				t.Errorf("server page shown = %v, want %v", page, tt.wantBody != "")
			}
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body lacks %q", tt.wantBody)
			}
			if strings.Contains(body, "fire") || (tt.wantCode == http.StatusInternalServerError) != strings.Contains(logs, "fire") {
				t.Errorf("body %q, logs %q; want the cause in the log only", body, logs)
			}
			if tt.giveErr != nil && strings.Contains(body, "here.") {
				t.Error("a failed change shows its success notice")
			}
		})
	}
}

func TestAccessChanges_Refused(t *testing.T) {
	for _, tt := range []struct {
		name, method, path string
		wantCode           int
	}{
		{name: "bad id", method: "POST", path: "/servers/x/access/grant", wantCode: http.StatusNotFound},
		{name: "zero id", method: "POST", path: "/servers/0/access/revoke", wantCode: http.StatusNotFound},
		{name: "unknown change", method: "POST", path: "/servers/1/access/delete", wantCode: http.StatusNotFound},
		{name: "GET a change", method: "GET", path: "/servers/1/access/grant", wantCode: http.StatusMethodNotAllowed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{}
			rec, _ := request(accessHandler("", a), tt.method, tt.path, goodToken, url.Values{"username": {"dave"}}, nil)
			if rec.Code != tt.wantCode || len(a.changes) != 0 {
				t.Errorf("status %d, changes %v; want %d and none", rec.Code, a.changes, tt.wantCode)
			}
		})
	}
	a := &fakeAccounts{}
	if rec, _ := request(accessHandler("", a), "POST", "/servers/1/access/grant", "", url.Values{"username": {"dave"}}, nil); rec.Code != http.StatusSeeOther || len(a.changes) != 0 {
		t.Errorf("no session: %d, changes %v; want the login redirect and none", rec.Code, a.changes)
	}
	big := url.Values{"username": {strings.Repeat("x", maxForm)}}
	if rec, _ := request(accessHandler("", a), "POST", "/servers/1/access/grant", goodToken, big, nil); rec.Code != http.StatusBadRequest || len(a.changes) != 0 {
		t.Errorf("oversized form: %d, changes %v; want 400 and none", rec.Code, a.changes)
	}
}

// TestAccessWithRealAccounts runs the access section against the real
// panel accounts: an owner grants a viewer and revokes them, and is told
// why the panel refuses an owner grant and an unknown user.
func TestAccessWithRealAccounts(t *testing.T) {
	database := realDB(t)
	a, bobPassword := realAccountsOn(t, database, "bob")
	if _, _, err := a.CreateUser(t.Context(), panel.CLI, "dave", false); err != nil {
		t.Fatal(err)
	}
	srv, err := panel.NewStore(database).Add(t.Context(), "/srv", panel.NewServer{
		Name: "demo", Dir: "/srv/demo", Jar: "server.jar", JavaPath: "java", Port: 25565, MemLimitMB: 2048,
	})
	if err != nil || srv.ID != 1 {
		t.Fatalf("add server: %v, id %d; want the fake panel's server 1", err, srv.ID)
	}
	if err := a.GrantRole(t.Context(), panel.CLI, srv.ID, "bob", panel.RoleOwner); err != nil {
		t.Fatal(err)
	}
	h := accessHandler(panel.RoleOwner, a)
	rec, _ := request(h, "POST", "/login", "", url.Values{"username": {"bob"}, "password": {bobPassword}}, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login: %d", rec.Code)
	}
	bob := rec.Result().Cookies()[0].Value

	for _, step := range []struct {
		name     string
		path     string
		form     url.Values
		wantCode int
		want     string
		wantDave bool // dave's row is on the page
	}{
		{name: "grant viewer", path: "/servers/1/access/grant", form: url.Values{"username": {"Dave"}, "role": {"viewer"}},
			wantCode: http.StatusOK, want: "Dave is now viewer here.", wantDave: true},
		{name: "grant owner", path: "/servers/1/access/grant", form: url.Values{"username": {"dave"}, "role": {"owner"}},
			wantCode: http.StatusForbidden, want: "Only an admin can grant, change or revoke the owner role.", wantDave: true},
		{name: "grant to nobody", path: "/servers/1/access/grant", form: url.Values{"username": {"nobody"}, "role": {"viewer"}},
			wantCode: http.StatusNotFound, want: "No user has that name.", wantDave: true},
		{name: "revoke", path: "/servers/1/access/revoke", form: url.Values{"username": {"dave"}},
			wantCode: http.StatusOK, want: "dave no longer has a role here."},
	} {
		rec, _ := request(h, "POST", step.path, bob, step.form, nil)
		body := rec.Body.String()
		if rec.Code != step.wantCode || !strings.Contains(body, step.want) {
			t.Errorf("%s: status %d, want %d with %q", step.name, rec.Code, step.wantCode, step.want)
		}
		if got := slices.Contains(rows(t, body), "dave viewer"); got != step.wantDave {
			t.Errorf("%s: dave listed as viewer = %v, want %v", step.name, got, step.wantDave)
		}
	}
}
