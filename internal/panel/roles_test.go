package panel

import (
	"errors"
	"testing"
)

// roleFixture is a server with an owner ("owner" and "owner2"), an
// operator, a viewer, an admin ("root") with no role, and two users with
// no role ("stranger" and "target").
type roleFixture struct {
	a      *Accounts
	server int64
	users  map[string]User
}

func newRoleFixture(t *testing.T) roleFixture {
	t.Helper()
	a := newAccounts(t)
	srv, err := NewStore(a.db).Add(t.Context(), serversDir, validServer())
	if err != nil {
		t.Fatal(err)
	}
	f := roleFixture{a: a, server: srv.ID, users: map[string]User{}}
	// The users never log in, so they skip CreateUser's password hashing.
	for _, name := range []string{"root", "owner", "owner2", "op", "viewer", "stranger", "target"} {
		u := User{Username: name, Admin: name == "root"}
		if err := a.db.QueryRowContext(t.Context(), `INSERT INTO users (username, password_hash, is_admin) VALUES (?, ?, ?) RETURNING id`,
			name, a.dummy, u.Admin).Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
		f.users[name] = u
	}
	for name, role := range map[string]Role{"owner": RoleOwner, "owner2": RoleOwner, "op": RoleOperator, "viewer": RoleViewer} {
		if _, err := a.db.ExecContext(t.Context(), `INSERT INTO server_roles VALUES (?, ?, ?)`, f.users[name].ID, srv.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f roleFixture) actor(name string) Actor {
	return Actor{UserID: f.users[name].ID, Admin: f.users[name].Admin}
}

// roleOf returns name's role on the fixture's server, "" for none.
func (f roleFixture) roleOf(t *testing.T, name string) string {
	t.Helper()
	return scalar(t, f.a.db, `SELECT coalesce((SELECT role FROM server_roles WHERE user_id = ? AND server_id = ?), '')`,
		f.users[name].ID, f.server)
}

func TestGrantRole(t *testing.T) {
	tests := []struct {
		name     string
		by       string
		giveUser string
		giveRole Role
		wantErr  error
		wantUser string // whose role to check afterwards
		wantRole string
	}{
		{name: "admin grants viewer", by: "root", giveUser: "TARGET", giveRole: RoleViewer, wantUser: "target", wantRole: "viewer"},
		{name: "admin grants owner", by: "root", giveUser: "target", giveRole: RoleOwner, wantUser: "target", wantRole: "owner"},
		{name: "admin demotes an owner", by: "root", giveUser: "owner", giveRole: RoleViewer, wantUser: "owner", wantRole: "viewer"},
		{name: "admin grants a role twice", by: "root", giveUser: "op", giveRole: RoleOperator, wantUser: "op", wantRole: "operator"},
		{name: "owner grants operator", by: "owner", giveUser: "target", giveRole: RoleOperator, wantUser: "target", wantRole: "operator"},
		{name: "owner demotes an operator", by: "owner", giveUser: "op", giveRole: RoleViewer, wantUser: "op", wantRole: "viewer"},
		{name: "owner grants owner", by: "owner", giveUser: "target", giveRole: RoleOwner, wantErr: ErrOwnerRole, wantUser: "target"},
		{name: "owner demotes another owner", by: "owner", giveUser: "owner2", giveRole: RoleViewer, wantErr: ErrOwnerRole, wantUser: "owner2", wantRole: "owner"},
		{name: "owner demotes themselves", by: "owner", giveUser: "owner", giveRole: RoleOperator, wantErr: ErrOwnerRole, wantUser: "owner", wantRole: "owner"},
		{name: "operator grants", by: "op", giveUser: "target", giveRole: RoleViewer, wantErr: ErrForbidden, wantUser: "target"},
		{name: "viewer grants", by: "viewer", giveUser: "target", giveRole: RoleViewer, wantErr: ErrForbidden, wantUser: "target"},
		{name: "user with no role grants", by: "stranger", giveUser: "target", giveRole: RoleViewer, wantErr: ErrNotFound, wantUser: "target"},
		{name: "unknown user", by: "root", giveUser: "nobody", giveRole: RoleViewer, wantErr: ErrUserNotFound, wantUser: "target"},
		{name: "invalid role", by: "root", giveUser: "target", giveRole: "admin", wantErr: ErrInvalidRole, wantUser: "target"},
		{name: "invalid role from a viewer", by: "viewer", giveUser: "target", giveRole: "admin", wantErr: ErrForbidden, wantUser: "target"},
		{name: "invalid role from a user with no role", by: "stranger", giveUser: "target", giveRole: "", wantErr: ErrNotFound, wantUser: "target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRoleFixture(t)
			err := f.a.GrantRole(t.Context(), f.actor(tt.by), f.server, tt.giveUser, tt.giveRole)
			if !errors.Is(err, tt.wantErr) || errors.Is(err, ErrOwnerRole) != (tt.wantErr == ErrOwnerRole) {
				t.Errorf("GrantRole: %v, want %v", err, tt.wantErr)
			}
			if got := f.roleOf(t, tt.wantUser); got != tt.wantRole {
				t.Errorf("%s's role = %q, want %q", tt.wantUser, got, tt.wantRole)
			}
		})
	}
}

func TestRevokeRole(t *testing.T) {
	tests := []struct {
		name     string
		by       string
		giveUser string
		wantErr  error
		wantRole string // giveUser's role afterwards
	}{
		{name: "admin revokes an owner", by: "root", giveUser: "owner"},
		{name: "owner revokes an operator", by: "owner", giveUser: "OP"},
		{name: "owner revokes another owner", by: "owner", giveUser: "owner2", wantErr: ErrOwnerRole, wantRole: "owner"},
		{name: "owner revokes themselves", by: "owner", giveUser: "owner", wantErr: ErrOwnerRole, wantRole: "owner"},
		{name: "operator revokes a viewer", by: "op", giveUser: "viewer", wantErr: ErrForbidden, wantRole: "viewer"},
		{name: "user with no role revokes", by: "stranger", giveUser: "viewer", wantErr: ErrNotFound, wantRole: "viewer"},
		{name: "user who has no role", by: "owner", giveUser: "target"},
		{name: "unknown user", by: "root", giveUser: "nobody", wantErr: ErrUserNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRoleFixture(t)
			err := f.a.RevokeRole(t.Context(), f.actor(tt.by), f.server, tt.giveUser)
			if !errors.Is(err, tt.wantErr) || errors.Is(err, ErrOwnerRole) != (tt.wantErr == ErrOwnerRole) {
				t.Errorf("RevokeRole: %v, want %v", err, tt.wantErr)
			}
			if tt.giveUser == "nobody" {
				return
			}
			if got := f.roleOf(t, canonicalName(tt.giveUser)); got != tt.wantRole {
				t.Errorf("%s's role = %q, want %q", tt.giveUser, got, tt.wantRole)
			}
		})
	}
}

func canonicalName(name string) string {
	name, _ = canonicalUsername(name)
	return name
}

func TestRoles(t *testing.T) {
	f := newRoleFixture(t)
	for _, by := range []string{"root", "owner"} {
		list, err := f.a.Roles(t.Context(), f.actor(by), f.server)
		if err != nil {
			t.Fatalf("Roles by %s: %v", by, err)
		}
		want := []Grant{{"op", RoleOperator}, {"owner", RoleOwner}, {"owner2", RoleOwner}, {"viewer", RoleViewer}}
		if len(list) != len(want) {
			t.Fatalf("Roles by %s = %v, want %v", by, list, want)
		}
		for i := range want {
			if list[i] != want[i] {
				t.Errorf("Roles by %s [%d] = %v, want %v", by, i, list[i], want[i])
			}
		}
	}
	for by, wantErr := range map[string]error{"op": ErrForbidden, "viewer": ErrForbidden, "stranger": ErrNotFound} {
		if list, err := f.a.Roles(t.Context(), f.actor(by), f.server); !errors.Is(err, wantErr) || list != nil {
			t.Errorf("Roles by %s = %v, %v; want %v", by, list, err, wantErr)
		}
	}
}

func TestRoles_UnknownServer(t *testing.T) {
	f := newRoleFixture(t)
	root := f.actor("root")
	if _, err := f.a.Roles(t.Context(), root, f.server+1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Roles: %v, want ErrNotFound", err)
	}
	if err := f.a.GrantRole(t.Context(), root, f.server+1, "target", RoleViewer); !errors.Is(err, ErrNotFound) {
		t.Errorf("GrantRole: %v, want ErrNotFound", err)
	}
	if err := f.a.RevokeRole(t.Context(), root, f.server+1, "target"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RevokeRole: %v, want ErrNotFound", err)
	}
}

func TestRoles_Audit(t *testing.T) {
	f := newRoleFixture(t)
	if err := f.a.GrantRole(t.Context(), f.actor("owner"), f.server, "target", RoleOperator); err != nil {
		t.Fatal(err)
	}
	if err := f.a.RevokeRole(t.Context(), CLI, f.server, "target"); err != nil {
		t.Fatal(err)
	}
	if err := f.a.RevokeRole(t.Context(), CLI, f.server, "target"); err != nil {
		t.Fatalf("revoking a role twice: %v", err)
	}
	got := scalar(t, f.a.db, `SELECT group_concat(coalesce(user_id, 'cli') || '|' || server_id || '|' || action || '|' || detail, ',')
		FROM (SELECT * FROM audit_log WHERE action LIKE 'role%' ORDER BY id)`)
	want := "2|1|role_grant|target operator,cli|1|role_revoke|target"
	if got != want {
		t.Errorf("role audit rows = %q, want %q (one row per change)", got, want)
	}
}

func TestMayChangeRole(t *testing.T) {
	admin, owner := Actor{UserID: 1, Admin: true}, Actor{UserID: 2}
	tests := []struct {
		by       Actor
		from, to Role
		want     bool
	}{
		{by: owner, from: "", to: RoleViewer, want: true},
		{by: owner, from: RoleViewer, to: RoleOperator, want: true},
		{by: owner, from: RoleOperator, to: "", want: true},
		{by: owner, from: "", to: RoleOwner, want: false},
		{by: owner, from: RoleOwner, to: RoleViewer, want: false},
		{by: owner, from: RoleOwner, to: "", want: false},
		{by: admin, from: "", to: RoleOwner, want: true},
		{by: admin, from: RoleOwner, to: "", want: true},
	}
	for _, tt := range tests {
		if got := MayChangeRole(tt.by, tt.from, tt.to); got != tt.want {
			t.Errorf("MayChangeRole(admin %v, %q -> %q) = %v, want %v", tt.by.Admin, tt.from, tt.to, got, tt.want)
		}
	}
}

func TestErrOwnerRoleIsForbidden(t *testing.T) {
	if !errors.Is(ErrOwnerRole, ErrForbidden) {
		t.Error("ErrOwnerRole is not an ErrForbidden: callers that only know ErrForbidden would not refuse it")
	}
}

func TestParseRole(t *testing.T) {
	for _, give := range []string{"viewer", "operator", "owner"} {
		if got, err := ParseRole(give); err != nil || string(got) != give {
			t.Errorf("ParseRole(%q) = %q, %v", give, got, err)
		}
	}
	for _, give := range []string{"", "admin", "Owner"} {
		if _, err := ParseRole(give); !errors.Is(err, ErrInvalidRole) {
			t.Errorf("ParseRole(%q): %v, want ErrInvalidRole", give, err)
		}
	}
}
