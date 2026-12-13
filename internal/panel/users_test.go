package panel

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
)

func newAccounts(t *testing.T) *Accounts {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	a, err := NewAccounts(t.Context(), database)
	if err != nil {
		t.Fatalf("NewAccounts: %v", err)
	}
	return a
}

// mustCreate adds a user through the command line and returns it with its
// generated password.
func mustCreate(t *testing.T, a *Accounts, name string, admin bool) (User, string) {
	t.Helper()
	u, password, err := a.CreateUser(t.Context(), CLI, name, admin)
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", name, err)
	}
	return u, password
}

func scalar(t *testing.T, database *sql.DB, query string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := database.QueryRowContext(context.Background(), query, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s.String
}

// addSession stores a session for user id directly, as login will.
func addSession(t *testing.T, a *Accounts, id int64, token string) {
	t.Helper()
	if _, err := a.db.ExecContext(t.Context(), `INSERT INTO sessions VALUES (?, ?, 'c', 'l', 'e')`, auth.HashToken(token), id); err != nil {
		t.Fatal(err)
	}
}

func sessionCount(t *testing.T, a *Accounts, id int64) string {
	t.Helper()
	return scalar(t, a.db, `SELECT count(*) FROM sessions WHERE user_id = ?`, id)
}

func TestCreateUser(t *testing.T) {
	a := newAccounts(t)
	u, password, err := a.CreateUser(t.Context(), CLI, "Alice", true)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if want := (User{ID: u.ID, Username: "alice", Admin: true}); u.ID == 0 || u != want {
		t.Errorf("CreateUser = %+v, want %+v", u, want)
	}
	if err := auth.CheckPassword(password); err != nil {
		t.Errorf("generated password %q breaks the rules: %v", password, err)
	}
	hash := scalar(t, a.db, `SELECT password_hash FROM users WHERE id = ?`, u.ID)
	if ok, err := a.hasher.Verify(t.Context(), hash, password); !ok || err != nil {
		t.Errorf("stored hash does not verify the generated password: %v, %v", ok, err)
	}
	if got := scalar(t, a.db, `SELECT (user_id IS NULL) || action || detail FROM audit_log`); got != "1user_addalice" {
		t.Errorf("audit row = %q, want the command line adding alice", got)
	}

	_, other, err := a.CreateUser(t.Context(), CLI, "bob", false)
	if err != nil || other == password {
		t.Errorf("second CreateUser: %v; passwords equal: %v", err, other == password)
	}
}

func TestCreateUser_Rejects(t *testing.T) {
	tests := []struct {
		name    string
		give    string
		wantErr error
	}{
		{name: "empty", give: "", wantErr: ErrInvalidUsername},
		{name: "space", give: "a b", wantErr: ErrInvalidUsername},
		{name: "33 characters", give: strings.Repeat("a", 33), wantErr: ErrInvalidUsername},
		{name: "starts with a dash", give: "-a", wantErr: ErrInvalidUsername},
		{name: "starts with a dot", give: ".a", wantErr: ErrInvalidUsername},
		{name: "non-ASCII", give: "jürgen", wantErr: ErrInvalidUsername},
		{name: "taken", give: "alice", wantErr: ErrUsernameTaken},
		{name: "taken in other case", give: "ALICE", wantErr: ErrUsernameTaken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			mustCreate(t, a, "alice", false)
			if u, _, err := a.CreateUser(t.Context(), CLI, tt.give, false); !errors.Is(err, tt.wantErr) {
				t.Errorf("CreateUser(%q) = %+v, %v; want %v", tt.give, u, err, tt.wantErr)
			}
		})
	}
	a := newAccounts(t)
	for _, name := range []string{"a", "r1ck", "first.last", "a_b-c", strings.Repeat("z", 32)} {
		if _, _, err := a.CreateUser(t.Context(), CLI, name, false); err != nil {
			t.Errorf("CreateUser(%q): %v, want it accepted", name, err)
		}
	}
}

func TestUserManagement_AdminsOnly(t *testing.T) {
	a := newAccounts(t)
	bob, _ := mustCreate(t, a, "bob", false)
	asBob := Actor{UserID: bob.ID}
	ctx := t.Context()
	calls := map[string]func() error{
		"Users":         func() error { _, err := a.Users(ctx, asBob); return err },
		"UserByName":    func() error { _, err := a.UserByName(ctx, asBob, "bob"); return err },
		"CreateUser":    func() error { _, _, err := a.CreateUser(ctx, asBob, "carol", true); return err },
		"ResetPassword": func() error { _, err := a.ResetPassword(ctx, asBob, bob.ID); return err },
		"ResetTOTP":     func() error { return a.ResetTOTP(ctx, asBob, bob.ID) },
		"SetDisabled":   func() error { return a.SetDisabled(ctx, asBob, bob.ID, true) },
		"SetAdmin":      func() error { return a.SetAdmin(ctx, asBob, bob.ID, true) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, ErrForbidden) {
				t.Errorf("%s by a non-admin: %v, want ErrForbidden", name, err)
			}
		})
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM users`); got != "1" {
		t.Errorf("users after refused calls = %s, want 1", got)
	}
	if got := scalar(t, a.db, `SELECT is_admin || disabled FROM users WHERE id = ?`, bob.ID); got != "00" {
		t.Errorf("bob's admin, disabled after refused calls = %s, want 00", got)
	}
}

func TestUsers(t *testing.T) {
	a := newAccounts(t)
	mustCreate(t, a, "carol", false)
	alice, _ := mustCreate(t, a, "alice", true)
	list, err := a.Users(t.Context(), CLI)
	if err != nil || len(list) != 2 || list[0] != alice || list[1].Username != "carol" {
		t.Errorf("Users = %+v, %v; want alice then carol", list, err)
	}
	if u, err := a.UserByName(t.Context(), CLI, "ALICE"); err != nil || u != alice {
		t.Errorf("UserByName(ALICE) = %+v, %v; want %+v", u, err, alice)
	}
	if _, err := a.UserByName(t.Context(), CLI, "dave"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("UserByName(dave): %v, want ErrUserNotFound", err)
	}
}

func TestResetPassword(t *testing.T) {
	a := newAccounts(t)
	u, old := mustCreate(t, a, "alice", false)
	addSession(t, a, u.ID, "t1")
	addSession(t, a, u.ID, "t2")
	fresh, err := a.ResetPassword(t.Context(), CLI, u.ID)
	if err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	hash := scalar(t, a.db, `SELECT password_hash FROM users WHERE id = ?`, u.ID)
	if ok, _ := a.hasher.Verify(t.Context(), hash, fresh); !ok {
		t.Error("the new password does not verify")
	}
	if ok, _ := a.hasher.Verify(t.Context(), hash, old); ok {
		t.Error("the old password still verifies")
	}
	if got := sessionCount(t, a, u.ID); got != "0" {
		t.Errorf("alice has %s sessions after a reset, want 0", got)
	}
	if got := scalar(t, a.db, `SELECT action || detail FROM audit_log ORDER BY id DESC LIMIT 1`); got != "password_resetalice" {
		t.Errorf("last audit row = %q, want the reset of alice's password", got)
	}
	if _, err := a.ResetPassword(t.Context(), CLI, 99); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("ResetPassword(unknown): %v, want ErrUserNotFound", err)
	}
}

func TestResetTOTP(t *testing.T) {
	a := newAccounts(t)
	u, _ := mustCreate(t, a, "alice", false)
	if _, err := a.db.ExecContext(t.Context(), `UPDATE users SET totp_secret = 'S', totp_last_step = 9 WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	addSession(t, a, u.ID, "alice-token")
	if err := a.ResetTOTP(t.Context(), CLI, u.ID); err != nil {
		t.Fatalf("ResetTOTP: %v", err)
	}
	if got := sessionCount(t, a, u.ID); got != "0" {
		t.Errorf("alice has %s sessions after a TOTP reset, want 0", got)
	}
	if got := scalar(t, a.db, `SELECT coalesce(totp_secret, 'NULL') || totp_last_step FROM users WHERE id = ?`, u.ID); got != "NULL0" {
		t.Errorf("secret and step after a reset = %s, want NULL0", got)
	}
	if got := scalar(t, a.db, `SELECT action || detail FROM audit_log ORDER BY id DESC LIMIT 1`); got != "totp_resetalice" {
		t.Errorf("last audit row = %q, want the TOTP reset of alice", got)
	}
	if err := a.ResetTOTP(t.Context(), CLI, 99); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("ResetTOTP(unknown): %v, want ErrUserNotFound", err)
	}
}

func TestSetDisabled(t *testing.T) {
	a := newAccounts(t)
	admin, _ := mustCreate(t, a, "root", true)
	u, _ := mustCreate(t, a, "alice", false)
	addSession(t, a, u.ID, "t1")
	asAdmin := Actor{UserID: admin.ID, Admin: true}

	if err := a.SetDisabled(t.Context(), asAdmin, u.ID, true); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if got, _ := a.UserByName(t.Context(), CLI, "alice"); !got.Disabled {
		t.Error("alice is not disabled")
	}
	if got := sessionCount(t, a, u.ID); got != "0" {
		t.Errorf("a disabled user keeps %s sessions, want 0", got)
	}
	if err := a.SetDisabled(t.Context(), asAdmin, u.ID, false); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if got, _ := a.UserByName(t.Context(), CLI, "alice"); got.Disabled {
		t.Error("alice is still disabled")
	}
	if got := scalar(t, a.db, `SELECT group_concat(user_id || action || detail, ',') FROM audit_log WHERE action LIKE 'user_%able'`); got != "1user_disablealice,1user_enablealice" {
		t.Errorf("audit rows = %q, want root disabling then enabling alice", got)
	}
	if err := a.SetDisabled(t.Context(), asAdmin, 99, true); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("SetDisabled(unknown): %v, want ErrUserNotFound", err)
	}
}

func TestAdminRules(t *testing.T) {
	tests := []struct {
		name    string
		act     func(a *Accounts, root, second User) error
		wantErr error
	}{
		{
			name: "disable yourself",
			act: func(a *Accounts, root, _ User) error {
				return a.SetDisabled(context.Background(), actorOf(root), root.ID, true)
			},
			wantErr: ErrSelf,
		},
		{
			name: "remove your own admin",
			act: func(a *Accounts, root, _ User) error {
				return a.SetAdmin(context.Background(), actorOf(root), root.ID, false)
			},
			wantErr: ErrSelf,
		},
		{
			name:    "disable the last admin",
			act:     func(a *Accounts, root, _ User) error { return a.SetDisabled(context.Background(), CLI, root.ID, true) },
			wantErr: ErrLastAdmin,
		},
		{
			name:    "remove the last admin",
			act:     func(a *Accounts, root, _ User) error { return a.SetAdmin(context.Background(), CLI, root.ID, false) },
			wantErr: ErrLastAdmin,
		},
		{
			name: "disable an admin while another is enabled",
			act: func(a *Accounts, root, second User) error {
				if err := a.SetAdmin(context.Background(), CLI, second.ID, true); err != nil {
					return err
				}
				return a.SetDisabled(context.Background(), Actor{UserID: second.ID, Admin: true}, root.ID, true)
			},
		},
		{
			name: "the other admin is disabled",
			act: func(a *Accounts, root, second User) error {
				if err := a.SetAdmin(context.Background(), CLI, second.ID, true); err != nil {
					return err
				}
				if err := a.SetDisabled(context.Background(), actorOf(root), second.ID, true); err != nil {
					return err
				}
				return a.SetAdmin(context.Background(), CLI, root.ID, false)
			},
			wantErr: ErrLastAdmin,
		},
		{
			// Recovery from the command line when every admin is disabled:
			// the rule protects enabled admins only.
			name: "demote a disabled admin when no admin is enabled",
			act: func(a *Accounts, root, _ User) error {
				if _, err := a.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, root.ID); err != nil {
					return err
				}
				return a.SetAdmin(context.Background(), CLI, root.ID, false)
			},
		},
		{
			name: "disable a user when no admin is enabled",
			act: func(a *Accounts, root, second User) error {
				if _, err := a.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, root.ID); err != nil {
					return err
				}
				return a.SetDisabled(context.Background(), CLI, second.ID, true)
			},
		},
		{
			name: "disable a user who is not an admin",
			act: func(a *Accounts, _, second User) error {
				return a.SetDisabled(context.Background(), CLI, second.ID, true)
			},
			wantErr: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			root, _ := mustCreate(t, a, "root", true)
			second, _ := mustCreate(t, a, "second", false)
			if err := tt.act(a, root, second); !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Errorf("%s: %v, want %v", tt.name, err, tt.wantErr)
			}
		})
	}
}

func TestSetAdmin(t *testing.T) {
	a := newAccounts(t)
	mustCreate(t, a, "root", true)
	u, _ := mustCreate(t, a, "alice", false)
	addSession(t, a, u.ID, "alice-token")
	if err := a.SetAdmin(t.Context(), CLI, u.ID, true); err != nil {
		t.Fatalf("SetAdmin(true): %v", err)
	}
	if got, _ := a.UserByName(t.Context(), CLI, "alice"); !got.Admin {
		t.Error("alice is not an admin")
	}
	if got := sessionCount(t, a, u.ID); got != "1" {
		t.Errorf("alice has %s sessions after becoming an admin, want 1", got)
	}
	if err := a.SetAdmin(t.Context(), CLI, u.ID, false); err != nil {
		t.Fatalf("SetAdmin(false): %v", err)
	}
	if got := sessionCount(t, a, u.ID); got != "0" {
		t.Errorf("alice has %s sessions after losing admin, want 0: an open console would keep admin rights", got)
	}
	if got, _ := a.UserByName(t.Context(), CLI, "alice"); got.Admin {
		t.Error("alice is still an admin")
	}
	if got := scalar(t, a.db, `SELECT group_concat(action, ',') FROM audit_log WHERE detail = 'alice'`); got != "user_add,admin_grant,admin_revoke" {
		t.Errorf("audit actions for alice = %q", got)
	}
	if err := a.SetAdmin(t.Context(), CLI, 99, true); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("SetAdmin(unknown): %v, want ErrUserNotFound", err)
	}
}

func actorOf(u User) Actor { return Actor{UserID: u.ID, Admin: u.Admin} }

func TestHasUsers(t *testing.T) {
	a := newAccounts(t)
	if has, err := a.HasUsers(t.Context()); has || err != nil {
		t.Errorf("HasUsers on a new panel = %v, %v; want false", has, err)
	}
	u, _ := mustCreate(t, a, "alice", false)
	if err := a.SetDisabled(t.Context(), CLI, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if has, err := a.HasUsers(t.Context()); !has || err != nil {
		t.Errorf("HasUsers with a disabled user = %v, %v; want true: the first admin exists", has, err)
	}
}
