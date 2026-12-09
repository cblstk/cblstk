package main

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

var passwordLine = regexp.MustCompile(`(?m)^password: (\S+)$`)

// mustRun runs a command line that must succeed and returns its stdout.
func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	code, stdout, stderr := runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("%s: exit %d, stderr %q", strings.Join(args, " "), code, stderr)
	}
	return stdout
}

// password returns the password a command printed.
func password(t *testing.T, stdout string) string {
	t.Helper()
	m := passwordLine.FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("no password line in %q", stdout)
	}
	return m[1]
}

// accounts opens the accounts in data, as the panel would.
func accounts(t *testing.T, data string) *panel.Accounts {
	t.Helper()
	database, err := db.Open(t.Context(), filepath.Join(data, "cblstk.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	a, err := panel.NewAccounts(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// login reports whether name can log in to data's panel with password.
func login(t *testing.T, data, name, password string) bool {
	t.Helper()
	_, _, err := accounts(t, data).Login(t.Context(), name, password, "", "127.0.0.1")
	if err != nil && !errors.Is(err, panel.ErrBadLogin) {
		t.Fatalf("Login(%s): %v", name, err)
	}
	return err == nil
}

// listUsers returns the rows of user list, without the header, as fields.
func listUsers(t *testing.T, data string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(mustRun(t, "user", "list", "-data", data)), "\n")
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "ID NAME ADMIN DISABLED TOTP" {
		t.Fatalf("user list header = %q", lines[0])
	}
	var rows []string
	for _, l := range lines[1:] {
		rows = append(rows, strings.Join(strings.Fields(l), " "))
	}
	return rows
}

func TestUserAddAndPasswd(t *testing.T) {
	data := t.TempDir()
	out := mustRun(t, "user", "add", "-data", data, "-name", "Alice", "-admin")
	checkOutput(t, "stdout", out, `added user "alice"`)
	first := password(t, out)
	if !login(t, data, "alice", first) {
		t.Fatal("alice cannot log in with the password user add printed")
	}

	out = mustRun(t, "user", "passwd", "-data", data, "-name", "alice")
	second := password(t, out)
	if second == first || !login(t, data, "alice", second) || login(t, data, "alice", first) {
		t.Error("after user passwd, alice must log in with the new password only")
	}
	mustRun(t, "user", "add", "-data", data, "-name", "bob")
	if got, want := listUsers(t, data), []string{"1 alice yes no no", "2 bob no no no"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("user list = %q, want %q", got, want)
	}
}

func TestUserDisableEnableAndResetTOTP(t *testing.T) {
	data := t.TempDir()
	mustRun(t, "user", "add", "-data", data, "-name", "root", "-admin")
	pw := password(t, mustRun(t, "user", "add", "-data", data, "-name", "alice"))

	checkOutput(t, "stdout", mustRun(t, "user", "disable", "-data", data, "-name", "alice"), `disabled user "alice"`)
	if login(t, data, "alice", pw) {
		t.Error("a disabled user can log in")
	}
	if got := listUsers(t, data)[0]; got != "2 alice no yes no" {
		t.Errorf("alice after disable = %q", got)
	}
	checkOutput(t, "stdout", mustRun(t, "user", "enable", "-data", data, "-name", "alice"), `enabled user "alice"`)
	if !login(t, data, "alice", pw) {
		t.Error("an enabled user cannot log in")
	}

	database, err := db.Open(t.Context(), filepath.Join(data, "cblstk.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = database.ExecContext(t.Context(), `UPDATE users SET totp_secret = 'GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ' WHERE username = 'alice'`)
	_ = database.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got := listUsers(t, data)[0]; got != "2 alice no no yes" {
		t.Errorf("alice with TOTP on = %q", got)
	}
	checkOutput(t, "stdout", mustRun(t, "user", "reset-totp", "-data", data, "-name", "alice"), `turned off two-factor login for "alice"`)
	if got := listUsers(t, data)[0]; got != "2 alice no no no" {
		t.Errorf("alice after reset-totp = %q", got)
	}
}

func TestUserGrantAndRevoke(t *testing.T) {
	data := t.TempDir()
	mustRun(t, "server", "add", "-data", data, "-name", "demo", "-jar", "server.jar")
	mustRun(t, "user", "add", "-data", data, "-name", "alice")
	roles := func() string {
		list, err := accounts(t, data).Roles(t.Context(), panel.CLI, 1)
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, g := range list {
			s = append(s, g.Username+" "+string(g.Role))
		}
		return strings.Join(s, ",")
	}

	checkOutput(t, "stdout", mustRun(t, "user", "grant", "-data", data, "-name", "alice", "-server", "demo", "-role", "operator"),
		`granted operator on "demo" to "alice"`)
	if got := roles(); got != "alice operator" {
		t.Errorf("roles after grant = %q", got)
	}
	checkOutput(t, "stdout", mustRun(t, "user", "revoke", "-data", data, "-name", "alice", "-server", "demo"),
		`revoked "alice"'s role on "demo"`)
	if got := roles(); got != "" {
		t.Errorf("roles after revoke = %q", got)
	}
}

func TestUserCommandErrors(t *testing.T) {
	data := t.TempDir()
	mustRun(t, "server", "add", "-data", data, "-name", "demo", "-jar", "server.jar")
	mustRun(t, "user", "add", "-data", data, "-name", "alice", "-admin")
	tests := []struct {
		name       string
		giveArgs   []string
		wantCode   int
		wantStderr string
	}{
		{name: "no subcommand", giveArgs: []string{"user"}, wantCode: exitUsage, wantStderr: "Usage: cblstk user"},
		{name: "unknown subcommand", giveArgs: []string{"user", "rm"}, wantCode: exitUsage, wantStderr: `unknown user command "rm"`},
		{name: "add with a bad name", giveArgs: []string{"user", "add", "-data", data, "-name", "-x"}, wantCode: exitUsage, wantStderr: "invalid username"},
		{name: "add without a name", giveArgs: []string{"user", "add", "-data", data}, wantCode: exitUsage, wantStderr: "invalid username"},
		{name: "add a taken name", giveArgs: []string{"user", "add", "-data", data, "-name", "ALICE"}, wantCode: exitError, wantStderr: "already taken"},
		{name: "passwd for an unknown user", giveArgs: []string{"user", "passwd", "-data", data, "-name", "bob"}, wantCode: exitError, wantStderr: "user not found"},
		{name: "disable the last admin", giveArgs: []string{"user", "disable", "-data", data, "-name", "alice"}, wantCode: exitError, wantStderr: "at least one enabled admin"},
		{name: "grant on an unknown server", giveArgs: []string{"user", "grant", "-data", data, "-name", "alice", "-server", "smp", "-role", "viewer"}, wantCode: exitError, wantStderr: "server not found"},
		{name: "grant a bad role", giveArgs: []string{"user", "grant", "-data", data, "-name", "alice", "-server", "demo", "-role", "admin"}, wantCode: exitUsage, wantStderr: "invalid role"},
		{name: "revoke for an unknown user", giveArgs: []string{"user", "revoke", "-data", data, "-name", "bob", "-server", "demo"}, wantCode: exitError, wantStderr: "user not found"},
		{name: "stray arguments", giveArgs: []string{"user", "list", "-data", data, "extra"}, wantCode: exitUsage, wantStderr: "takes no arguments"},
		{name: "list -h", giveArgs: []string{"user", "list", "-h"}, wantCode: exitOK, wantStderr: "-data"},
		{name: "unusable data dir", giveArgs: []string{"user", "list", "-data", "/proc/cblstk"}, wantCode: exitError, wantStderr: "cblstk user list:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, tt.giveArgs...)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr)
			}
			checkOutput(t, "stderr", stderr, tt.wantStderr)
			if code != exitOK && passwordLine.MatchString(stdout) {
				t.Errorf("a failed command printed a password: %q", stdout)
			}
		})
	}
}
