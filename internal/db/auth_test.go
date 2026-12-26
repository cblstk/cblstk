package db

import (
	"context"
	"database/sql"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db/migrations"
)

// authDB is a migrated database with one server (id 1) and one user
// (id 1, "alice").
func authDB(t *testing.T) *sql.DB {
	t.Helper()
	db, _ := openTemp(t, "cblstk.db")
	mustExec(t, db, `INSERT INTO servers (name, node_id, dir, jar, java_path, port, mem_limit_mb)
		VALUES ('demo', 1, '/srv/demo', 'server.jar', 'java', 25565, 2048)`)
	mustExec(t, db, `INSERT INTO users (username, password_hash) VALUES ('alice', '$argon2id$x')`)
	return db
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// passkeyRow inserts a passkey: user, name, credential, count, synced.
const passkeyRow = `INSERT INTO passkeys (user_id, name, credential_id, public_key, sign_count, backup_eligible, created_at)
	VALUES (?1, ?2, CAST(?3 AS BLOB), x'01', ?4, ?5, 'c')`

// aProvider is login provider 1, and aLink links a user to a sub there.
const (
	aProvider = `INSERT INTO oidc_providers (name, issuer, client_id, client_secret) VALUES ('Forgejo', 'https://git.example', 'id', 's'); `
	aLink     = `INSERT INTO oidc_links VALUES (?1, ?2, ?3, 'alice')`
	bobToo    = `; INSERT INTO users (id, username, password_hash) VALUES (2, 'bob', 'h'); INSERT INTO oidc_links VALUES (2, 1, ?4, 'bob')`
)

func TestAuthSchemaConstraints(t *testing.T) {
	token := strings.Repeat("t", 32)
	tests := []struct {
		name    string
		query   string
		args    []any
		wantErr bool
	}{
		{name: "user", query: `INSERT INTO users (username, password_hash) VALUES ('bob', 'h')`},
		{name: "duplicate username", query: `INSERT INTO users (username, password_hash) VALUES ('alice', 'h')`, wantErr: true},
		{name: "username differing only in case", query: `INSERT INTO users (username, password_hash) VALUES ('Alice', 'h')`, wantErr: true},
		{name: "admin flag 1", query: `INSERT INTO users (username, password_hash, is_admin) VALUES ('bob', 'h', 1)`},
		{name: "admin flag 2", query: `INSERT INTO users (username, password_hash, is_admin) VALUES ('bob', 'h', 2)`, wantErr: true},
		{name: "disabled flag 2", query: `INSERT INTO users (username, password_hash, disabled) VALUES ('bob', 'h', 2)`, wantErr: true},
		{name: "TOTP step with a secret", query: `INSERT INTO users (username, password_hash, totp_secret, totp_last_step) VALUES ('bob', 'h', 'S', 7)`},
		{name: "TOTP step without a secret", query: `UPDATE users SET totp_last_step = 7 WHERE id = 1`, wantErr: true},
		{name: "second user without OIDC", query: `INSERT INTO users (username, password_hash, oidc_sub) VALUES ('bob', 'h', NULL)`},
		{name: "duplicate OIDC subject", query: `UPDATE users SET oidc_sub = 'x' WHERE id = 1; INSERT INTO users (username, password_hash, oidc_sub) VALUES ('bob', 'h', 'x')`, wantErr: true},
		{name: "session", query: `INSERT INTO sessions VALUES (?, 1, 'c', 'l', 'e')`, args: []any{[]byte(token)}},
		{name: "session hash not 32 bytes", query: `INSERT INTO sessions VALUES (?, 1, 'c', 'l', 'e')`, args: []any{[]byte("short")}, wantErr: true},
		{name: "session hash as text", query: `INSERT INTO sessions VALUES (?, 1, 'c', 'l', 'e')`, args: []any{token}, wantErr: true},
		{name: "session for unknown user", query: `INSERT INTO sessions VALUES (?, 99, 'c', 'l', 'e')`, args: []any{[]byte(token)}, wantErr: true},
		{name: "recovery code", query: `INSERT INTO recovery_codes VALUES (1, ?)`, args: []any{[]byte(token)}},
		{name: "recovery code not a hash", query: `INSERT INTO recovery_codes VALUES (1, ?)`, args: []any{[]byte("short")}, wantErr: true},
		{name: "recovery code for unknown user", query: `INSERT INTO recovery_codes VALUES (99, ?)`, args: []any{[]byte(token)}, wantErr: true},
		{name: "one recovery code twice", query: `INSERT INTO recovery_codes VALUES (1, ?1); INSERT INTO recovery_codes VALUES (1, ?1)`, args: []any{[]byte(token)}, wantErr: true},
		{name: "passkey", query: passkeyRow, args: []any{1, "phone", "id", 0, 1}},
		{name: "passkey for unknown user", query: passkeyRow, args: []any{99, "phone", "id", 0, 1}, wantErr: true},
		{name: "passkey without a name", query: passkeyRow, args: []any{1, "", "id", 0, 1}, wantErr: true},
		{name: "passkey without a credential", query: passkeyRow, args: []any{1, "phone", "", 0, 1}, wantErr: true},
		{name: "passkey with the largest count", query: passkeyRow, args: []any{1, "phone", "id", 1<<32 - 1, 1}},
		{name: "passkey with too large a count", query: passkeyRow, args: []any{1, "phone", "id", 1 << 32, 1}, wantErr: true},
		{name: "passkey synced flag 2", query: passkeyRow, args: []any{1, "phone", "id", 0, 2}, wantErr: true},
		{name: "one passkey twice", query: passkeyRow + "; " + passkeyRow, args: []any{1, "phone", "id", 0, 1}, wantErr: true},
		{name: "password flag 2", query: `UPDATE users SET has_password = 2 WHERE id = 1`, wantErr: true},
		{name: "login provider", query: aProvider},
		{name: "login provider with a name taken in another case", query: aProvider + `INSERT INTO oidc_providers (name, issuer, client_id, client_secret) VALUES ('FORGEJO', 'https://b.example', 'id', 's')`, wantErr: true},
		{name: "login provider with an address taken", query: aProvider + `INSERT INTO oidc_providers (name, issuer, client_id, client_secret) VALUES ('b', 'https://git.example', 'id', 's')`, wantErr: true},
		{name: "login provider without https", query: `INSERT INTO oidc_providers (name, issuer, client_id, client_secret) VALUES ('b', 'http://git.example', 'id', 's')`, wantErr: true},
		{name: "login provider without a secret", query: `INSERT INTO oidc_providers (name, issuer, client_id, client_secret) VALUES ('b', 'https://git.example', 'id', '')`, wantErr: true},
		{name: "link", query: aProvider + aLink, args: []any{1, 1, "42"}},
		{name: "link of unknown user", query: aProvider + aLink, args: []any{99, 1, "42"}, wantErr: true},
		{name: "link to unknown provider", query: aProvider + aLink, args: []any{1, 99, "42"}, wantErr: true},
		{name: "link to nobody there", query: aProvider + aLink, args: []any{1, 1, ""}, wantErr: true},
		{name: "second link to one provider", query: aProvider + aLink + `; INSERT INTO oidc_links VALUES (1, 1, '43', 'alice')`, args: []any{1, 1, "42"}, wantErr: true},
		{name: "links of two users", query: aProvider + aLink + bobToo, args: []any{1, 1, "42", "43"}},
		{name: "links of two users to one there", query: aProvider + aLink + bobToo, args: []any{1, 1, "42", "42"}, wantErr: true},
		{name: "role", query: `INSERT INTO server_roles VALUES (1, 1, 'viewer')`},
		{name: "unknown role", query: `INSERT INTO server_roles VALUES (1, 1, 'admin')`, wantErr: true},
		{name: "role on unknown server", query: `INSERT INTO server_roles VALUES (1, 99, 'viewer')`, wantErr: true},
		{name: "role for unknown user", query: `INSERT INTO server_roles VALUES (99, 1, 'viewer')`, wantErr: true},
		{name: "second role on one server", query: `INSERT INTO server_roles VALUES (1, 1, 'viewer'); INSERT INTO server_roles VALUES (1, 1, 'owner')`, wantErr: true},
		{name: "audit row", query: `INSERT INTO audit_log (user_id, server_id, action) VALUES (1, 1, 'start')`},
		{name: "audit row without user or server", query: `INSERT INTO audit_log (action, detail) VALUES ('login_failed', 'mallory')`},
		{name: "audit row for unknown user", query: `INSERT INTO audit_log (user_id, action) VALUES (99, 'login')`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := authDB(t)
			if _, err := db.ExecContext(context.Background(), tt.query, tt.args...); (err != nil) != tt.wantErr {
				t.Errorf("%s: %v, want error %t", tt.query, err, tt.wantErr)
			}
		})
	}
}

func TestAuthSchema_DeletingAUser(t *testing.T) {
	db := authDB(t)
	mustExec(t, db, `INSERT INTO sessions VALUES (?, 1, 'c', 'l', 'e')`, []byte(strings.Repeat("t", 32)))
	mustExec(t, db, `INSERT INTO server_roles VALUES (1, 1, 'owner')`)
	mustExec(t, db, `DELETE FROM users WHERE id = 1`)
	if got := queryString(t, db, "SELECT (SELECT count(*) FROM sessions) || ' ' || (SELECT count(*) FROM server_roles)"); got != "0 0" {
		t.Errorf("sessions and roles left after deleting their user = %q, want %q", got, "0 0")
	}
}

func TestAuthSchema_RemovingALoginProvider(t *testing.T) {
	db := authDB(t)
	mustExec(t, db, aProvider+aLink, 1, 1, "42")
	mustExec(t, db, `DELETE FROM oidc_providers`)
	mustExec(t, db, `INSERT INTO oidc_providers (name, issuer, client_id, client_secret) VALUES ('b', 'https://b.example', 'id', 's')`)
	if got := queryString(t, db, "SELECT (SELECT count(*) FROM oidc_links) || ' ' || id || ' ' || make_accounts FROM oidc_providers"); got != "0 2 0" {
		t.Errorf("links left, the next provider's id and if it makes accounts = %q, want 0, 2 and 0", got)
	}
}

func TestAuthSchema_AuditedUserCannotBeDeleted(t *testing.T) {
	db := authDB(t)
	mustExec(t, db, `INSERT INTO audit_log (user_id, action) VALUES (1, 'login')`)
	if _, err := db.ExecContext(context.Background(), `DELETE FROM users WHERE id = 1`); err == nil {
		t.Error("deleted a user the audit log refers to; users are disabled, never deleted")
	}
}

func TestAuthSchema_Defaults(t *testing.T) {
	db := authDB(t)
	got := queryString(t, db, `SELECT is_admin || disabled || has_password || totp_last_step || coalesce(totp_secret, 'NULL') FROM users WHERE id = 1`)
	if got != "0010NULL" {
		t.Errorf("new user is_admin, disabled, has_password, totp_last_step, totp_secret = %q, want 0, 0, 1, 0, NULL", got)
	}
	mustExec(t, db, `INSERT INTO audit_log (action) VALUES ('x')`)
	if at := queryString(t, db, "SELECT at FROM audit_log"); !strings.HasSuffix(at, "Z") || len(at) != len("2026-01-01T00:00:00.000Z") {
		t.Errorf("audit_log.at = %q, want a UTC timestamp with milliseconds", at)
	}
}

// TestUpgradeFromV1 migrates a database M1 left behind, with data in it.
func TestUpgradeFromV1(t *testing.T) {
	ctx := context.Background()
	v1sql, err := fs.ReadFile(migrations.FS, "0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	db := memDB(t)
	if err := migrate(ctx, db, fstest.MapFS{"0001_init.sql": {Data: v1sql}}); err != nil {
		t.Fatalf("migrate to v1: %v", err)
	}
	mustExec(t, db, `PRAGMA foreign_keys = ON`)
	mustExec(t, db, `INSERT INTO servers (name, node_id, dir, jar, java_path, port, mem_limit_mb)
		VALUES ('demo', 1, '/srv/demo', 'server.jar', 'java', 25565, 2048)`)
	mustExec(t, db, `INSERT INTO usage (server_id, started_at, mem_limit_mb) VALUES (1, '2026-12-01T00:00:00.000Z', 2048)`)

	if err := migrate(ctx, db, migrations.FS); err != nil {
		t.Fatalf("migrate v1 -> current: %v", err)
	}
	if got := queryString(t, db, "PRAGMA user_version"); got != "11" {
		t.Errorf("user_version = %s, want 11", got)
	}
	if got := queryString(t, db, "SELECT (SELECT count(*) FROM servers) || ' ' || (SELECT count(*) FROM usage) || ' ' || (SELECT count(*) FROM users)"); got != "1 1 0" {
		t.Errorf("servers, usage, users after the upgrade = %q, want %q", got, "1 1 0")
	}
	mustExec(t, db, `INSERT INTO users (username, password_hash) VALUES ('alice', 'h')`)
	mustExec(t, db, `INSERT INTO server_roles VALUES (1, 1, 'owner')`)
}
