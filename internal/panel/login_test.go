package panel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
)

// rfcSecret is RFC 6238's SHA-1 test secret; at rfcTime its code is
// rfcCode (step 37037037), and rfcEarlyCode is the step before's.
const (
	rfcSecret    = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	rfcCode      = "050471"
	rfcEarlyCode = "081804"
)

var rfcTime = time.Unix(1111111111, 0).UTC()

// at sets the accounts' clock.
func at(a *Accounts, t time.Time) { a.now = func() time.Time { return t } }

// withTOTP turns TOTP on for user id with the RFC secret, directly.
func withTOTP(t *testing.T, a *Accounts, id int64) {
	t.Helper()
	if _, err := a.db.ExecContext(t.Context(), `UPDATE users SET totp_secret = ? WHERE id = ?`, rfcSecret, id); err != nil {
		t.Fatal(err)
	}
}

func mustLogin(t *testing.T, a *Accounts, name, password, code string) (string, Session) {
	t.Helper()
	token, s, err := a.Login(t.Context(), name, password, code, "10.0.0.1")
	if err != nil {
		t.Fatalf("Login(%s): %v", name, err)
	}
	return token, s
}

func TestLogin(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", true)
	token, s := mustLogin(t, a, "ALICE", password, "")
	if s.User != alice || s.Actor() != (Actor{UserID: alice.ID, Admin: true}) {
		t.Errorf("Login session user = %+v, actor %+v; want alice, an admin", s.User, s.Actor())
	}
	if got, err := a.Session(t.Context(), token); err != nil || got.User != alice {
		t.Errorf("Session(login token) = %+v, %v; want alice", got.User, err)
	}
	if got := scalar(t, a.db, `SELECT user_id || action FROM audit_log ORDER BY id DESC LIMIT 1`); got != "1login" {
		t.Errorf("last audit row = %q, want alice's login", got)
	}
	second, _ := mustLogin(t, a, "alice", password, "")
	if second == token {
		t.Error("two logins share a token")
	}
}

func TestLogin_Fails(t *testing.T) {
	tests := []struct {
		name       string
		giveName   string
		givePass   string // "" means the right password
		setup      func(*testing.T, *Accounts, User)
		wantDetail string // audit_log detail
		wantUser   string // audit_log user_id, "" for NULL
	}{
		{name: "wrong password", giveName: "alice", givePass: "not the password", wantDetail: "alice", wantUser: "1"},
		{name: "unknown user", giveName: "nobody", wantDetail: "nobody"},
		{name: "invalid username", giveName: "my secret password", wantDetail: "(invalid)"},
		{name: "password too long", giveName: "alice", givePass: strings.Repeat("x", auth.MaxPasswordLength+1), wantDetail: "alice", wantUser: "1"},
		{
			name: "disabled user", giveName: "alice", wantDetail: "alice", wantUser: "1",
			setup: func(t *testing.T, a *Accounts, u User) {
				if _, err := a.db.ExecContext(t.Context(), `UPDATE users SET disabled = 1 WHERE id = ?`, u.ID); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			alice, password := mustCreate(t, a, "alice", false)
			if tt.setup != nil {
				tt.setup(t, a, alice)
			}
			pass := tt.givePass
			if pass == "" {
				pass = password
			}
			token, s, err := a.Login(t.Context(), tt.giveName, pass, "", "10.0.0.1")
			if !errors.Is(err, ErrBadLogin) || token != "" || s != (Session{}) {
				t.Errorf("Login = %q, %+v, %v; want ErrBadLogin and nothing else", token, s, err)
			}
			got := scalar(t, a.db, `SELECT coalesce(user_id, '') || '|' || action || '|' || detail FROM audit_log ORDER BY id DESC LIMIT 1`)
			if want := tt.wantUser + "|login_failed|" + tt.wantDetail; got != want {
				t.Errorf("last audit row = %q, want %q", got, want)
			}
		})
	}
}

func TestLogin_TOTP(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	withTOTP(t, a, alice.ID)
	for _, code := range []string{"", "000000", rfcCode + "0"} {
		if _, _, err := a.Login(t.Context(), "alice", password, code, "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
			t.Errorf("Login with code %q: %v, want ErrBadLogin", code, err)
		}
	}
	if _, _, err := a.Login(t.Context(), "alice", "wrong password", rfcCode, "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("Login with the right code and a wrong password: %v, want ErrBadLogin", err)
	}
	a.limiter.Succeeded("alice") // four failures so far; start the next part afresh
	mustLogin(t, a, "alice", password, rfcCode)
	if _, _, err := a.Login(t.Context(), "alice", password, rfcCode, "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("second login with the same code: %v, want ErrBadLogin", err)
	}
	if _, _, err := a.Login(t.Context(), "alice", password, rfcEarlyCode, "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("login with an older code after a newer one: %v, want ErrBadLogin", err)
	}
	if got := scalar(t, a.db, `SELECT totp_last_step FROM users WHERE id = ?`, alice.ID); got != "37037037" {
		t.Errorf("totp_last_step = %s, want 37037037", got)
	}
}

func TestLogin_Limited(t *testing.T) {
	a := newAccounts(t)
	_, password := mustCreate(t, a, "alice", false)
	for range 4 {
		_, _, _ = a.Login(t.Context(), "alice", "wrong password", "", "10.0.0.1")
	}
	mustLogin(t, a, "alice", password, "") // the fifth attempt succeeds and clears the count
	for range 5 {
		_, _, _ = a.Login(t.Context(), "Alice", "wrong password", "", "10.0.0.1")
	}
	if _, _, err := a.Login(t.Context(), "alice", password, "", "10.0.0.1"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("Login after 5 failures in any case: %v, want ErrTooManyAttempts", err)
	}
	if _, _, err := a.Login(t.Context(), "alice", password, "", "10.0.0.2"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("Login from another IP: %v, want ErrTooManyAttempts: the lock is on the username", err)
	}
}

func TestSession_Expiry(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		visits  []time.Duration // after login, each refreshing the session
		check   time.Duration
		wantErr bool
	}{
		{name: "fresh", check: time.Minute},
		{name: "idle just under 7 days", check: 7*24*time.Hour - time.Millisecond},
		{name: "idle 7 days", check: 7 * 24 * time.Hour, wantErr: true},
		{name: "visit 6 minutes in extends idle", visits: []time.Duration{6 * time.Minute}, check: 7*24*time.Hour + time.Minute},
		{name: "visit 5 minutes in is written", visits: []time.Duration{5 * time.Minute}, check: 7*24*time.Hour + time.Minute},
		{name: "visit 4 minutes in is not written", visits: []time.Duration{4 * time.Minute}, check: 7*24*time.Hour + time.Minute, wantErr: true},
		{name: "daily visits until day 30", visits: days(29), check: 30*24*time.Hour - time.Millisecond},
		{name: "daily visits past day 30", visits: days(29), check: 30 * 24 * time.Hour, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			at(a, start)
			_, password := mustCreate(t, a, "alice", false)
			token, _ := mustLogin(t, a, "alice", password, "")
			for _, v := range tt.visits {
				at(a, start.Add(v))
				if _, err := a.Session(t.Context(), token); err != nil {
					t.Fatalf("visit at %v: %v", v, err)
				}
			}
			at(a, start.Add(tt.check))
			if _, err := a.Session(t.Context(), token); tt.wantErr != errors.Is(err, ErrNoSession) || (!tt.wantErr && err != nil) {
				t.Errorf("Session at %v: %v, want ErrNoSession %v", tt.check, err, tt.wantErr)
			}
		})
	}
}

func days(n int) []time.Duration {
	var out []time.Duration
	for d := 1; d <= n; d++ {
		out = append(out, time.Duration(d)*24*time.Hour)
	}
	return out
}

func TestSession_Rejects(t *testing.T) {
	a := newAccounts(t)
	alice, password := mustCreate(t, a, "alice", false)
	token, _ := mustLogin(t, a, "alice", password, "")
	for _, bad := range []string{"", "x", strings.Repeat("a", 65), token + "x"} {
		if _, err := a.Session(t.Context(), bad); !errors.Is(err, ErrNoSession) {
			t.Errorf("Session(%q): %v, want ErrNoSession", bad, err)
		}
	}
	if _, err := a.db.ExecContext(t.Context(), `UPDATE users SET disabled = 1 WHERE id = ?`, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Session(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Errorf("Session of a disabled user: %v, want ErrNoSession", err)
	}
}

func TestLogout(t *testing.T) {
	a := newAccounts(t)
	_, password := mustCreate(t, a, "alice", false)
	token, s := mustLogin(t, a, "alice", password, "")
	other, _ := mustLogin(t, a, "alice", password, "")
	if err := a.Logout(t.Context(), s); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := a.Session(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Errorf("Session after logout: %v, want ErrNoSession", err)
	}
	if _, err := a.Session(t.Context(), other); err != nil {
		t.Errorf("the other session ended too: %v", err)
	}
	if got := scalar(t, a.db, `SELECT action FROM audit_log ORDER BY id DESC LIMIT 1`); got != "logout" {
		t.Errorf("last audit action = %q, want logout", got)
	}
}

func TestLogin_PrunesExpiredSessions(t *testing.T) {
	a := newAccounts(t)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at(a, start)
	_, password := mustCreate(t, a, "alice", false)
	mustLogin(t, a, "alice", password, "")
	at(a, start.Add(8*24*time.Hour))
	mustLogin(t, a, "alice", password, "")
	if got := scalar(t, a.db, `SELECT count(*) FROM sessions`); got != "1" {
		t.Errorf("sessions after a login = %s, want only the new one", got)
	}
}

func TestChangePassword(t *testing.T) {
	a := newAccounts(t)
	_, password := mustCreate(t, a, "alice", false)
	token, s := mustLogin(t, a, "alice", password, "")
	other, _ := mustLogin(t, a, "alice", password, "")
	const next = "a much better password"

	if err := a.ChangePassword(t.Context(), s, "wrong password", "", next); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("ChangePassword with a wrong current password: %v, want ErrWrongPassword", err)
	}
	if err := a.ChangePassword(t.Context(), s, password, "", "short"); !errors.Is(err, auth.ErrPasswordRules) {
		t.Errorf("ChangePassword to a short password: %v, want ErrPasswordRules", err)
	}
	if err := a.ChangePassword(t.Context(), s, password, "", next); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if _, err := a.Session(t.Context(), token); err != nil {
		t.Errorf("the session that changed the password ended: %v", err)
	}
	if _, err := a.Session(t.Context(), other); !errors.Is(err, ErrNoSession) {
		t.Errorf("another session survived the change: %v", err)
	}
	if _, _, err := a.Login(t.Context(), "alice", password, "", "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("Login with the old password: %v, want ErrBadLogin", err)
	}
	mustLogin(t, a, "alice", next, "")
	if got := scalar(t, a.db, `SELECT count(*) FROM audit_log WHERE action = 'password_change'`); got != "1" {
		t.Errorf("password_change audit rows = %s, want 1", got)
	}
}

func TestEnableTOTP(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	_, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	tests := []struct {
		name       string
		givePass   string
		giveSecret string
		giveCode   string
		wantErr    error
	}{
		{name: "malformed secret", givePass: password, giveSecret: "short", giveCode: rfcCode, wantErr: auth.ErrInvalidTOTPSecret},
		{name: "wrong password", givePass: "wrong password", giveSecret: rfcSecret, giveCode: rfcCode, wantErr: ErrWrongPassword},
		{name: "wrong code", givePass: password, giveSecret: rfcSecret, giveCode: "000000", wantErr: ErrWrongCode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := a.EnableTOTP(t.Context(), s, tt.givePass, tt.giveSecret, tt.giveCode); !errors.Is(err, tt.wantErr) {
				t.Errorf("EnableTOTP: %v, want %v", err, tt.wantErr)
			}
		})
	}
	a.limiter.Succeeded("alice")
	if _, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, rfcCode); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	if _, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, rfcCode); !errors.Is(err, ErrTOTPOn) {
		t.Errorf("EnableTOTP twice: %v, want ErrTOTPOn", err)
	}
	// The code used to turn TOTP on cannot log in.
	if _, _, err := a.Login(t.Context(), "alice", password, rfcCode, "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("Login with the set-up code: %v, want ErrBadLogin", err)
	}
	if got := scalar(t, a.db, `SELECT action FROM audit_log WHERE action LIKE 'totp%'`); got != "totp_on" {
		t.Errorf("TOTP audit action = %q, want totp_on", got)
	}
}

func TestDisableTOTP(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime.Add(-30*time.Second))
	alice, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	if err := a.DisableTOTP(t.Context(), s, password, rfcEarlyCode); !errors.Is(err, ErrTOTPOff) {
		t.Errorf("DisableTOTP while off: %v, want ErrTOTPOff", err)
	}
	withTOTP(t, a, alice.ID)
	if err := a.DisableTOTP(t.Context(), s, "wrong password", rfcEarlyCode); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("DisableTOTP with a wrong password: %v, want ErrWrongPassword", err)
	}
	if err := a.DisableTOTP(t.Context(), s, password, "000000"); !errors.Is(err, ErrWrongCode) {
		t.Errorf("DisableTOTP with a wrong code: %v, want ErrWrongCode", err)
	}
	a.limiter.Succeeded("alice")
	mustLogin(t, a, "alice", password, rfcEarlyCode) // uses the code of step 37037036
	if err := a.DisableTOTP(t.Context(), s, password, rfcEarlyCode); !errors.Is(err, ErrWrongCode) {
		t.Errorf("DisableTOTP with a code already used: %v, want ErrWrongCode", err)
	}
	if err := a.DisableTOTP(t.Context(), s, password, rfcCode); err != nil {
		t.Fatalf("DisableTOTP: %v", err)
	}
	if got := scalar(t, a.db, `SELECT coalesce(totp_secret, 'NULL') || totp_last_step FROM users WHERE id = ?`, alice.ID); got != "NULL0" {
		t.Errorf("secret and step after DisableTOTP = %s, want NULL0", got)
	}
	mustLogin(t, a, "alice", password, "")
}

func TestAccountChecks_Limited(t *testing.T) {
	a := newAccounts(t)
	_, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	for range 5 {
		_ = a.ChangePassword(t.Context(), s, "wrong password", "", "a much better password")
	}
	if err := a.ChangePassword(t.Context(), s, password, "", "a much better password"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("ChangePassword after 5 wrong current passwords: %v, want ErrTooManyAttempts", err)
	}
}

// TestSession_PrintsNoHash checks that formatting a session, in a log line
// or a test failure, names its user and never shows the token hash.
func TestSession_PrintsNoHash(t *testing.T) {
	a := newAccounts(t)
	_, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	for _, format := range []string{"%v", "%+v", "%s"} {
		got := fmt.Sprintf(format, s)
		if strings.Contains(got, s.tokenHash) || !strings.Contains(got, "alice") {
			t.Errorf("Sprintf(%s, session) = %q, want alice's name and no token hash", format, got)
		}
	}
}

// TestStartSession_RefusesChangedCredentials checks that a login whose
// password check raced a reset or a disable starts no session: the reset
// ends the user's sessions, so one inserted after it must not survive.
func TestStartSession_RefusesChangedCredentials(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Accounts, User) error
	}{
		{name: "password reset", change: func(a *Accounts, u User) error {
			_, err := a.ResetPassword(context.Background(), CLI, u.ID)
			return err
		}},
		{name: "user disabled", change: func(a *Accounts, u User) error {
			return a.SetDisabled(context.Background(), CLI, u.ID, true)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			alice, _ := mustCreate(t, a, "alice", false)
			c, found, err := a.credentials(t.Context(), "alice", true)
			if err != nil || !found {
				t.Fatalf("credentials: %v, %v", found, err)
			}
			if err := tt.change(a, alice); err != nil {
				t.Fatal(err)
			}
			if _, err := a.startSession(t.Context(), c.user, "", c.unchanged); !errors.Is(err, ErrBadLogin) {
				t.Errorf("startSession after the change: %v, want ErrBadLogin", err)
			}
			if got := sessionCount(t, a, alice.ID); got != "0" {
				t.Errorf("alice has %s sessions, want 0", got)
			}
		})
	}
}

// TestTOTPChanges_CountWrongCodes checks that a right password with a
// wrong code still counts against the limiter, so a session holder who
// knows the password cannot guess codes faster than the login form allows.
func TestTOTPChanges_CountWrongCodes(t *testing.T) {
	tests := []struct {
		name     string
		totpOn   bool
		giveCode func(a *Accounts, s Session, password, code string) error
	}{
		{name: "turn off", totpOn: true, giveCode: func(a *Accounts, s Session, password, code string) error {
			return a.DisableTOTP(context.Background(), s, password, code)
		}},
		{name: "turn on", giveCode: func(a *Accounts, s Session, password, code string) error {
			_, err := a.EnableTOTP(context.Background(), s, password, rfcSecret, code)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			at(a, rfcTime)
			alice, password := mustCreate(t, a, "alice", false)
			_, s := mustLogin(t, a, "alice", password, "")
			if tt.totpOn {
				withTOTP(t, a, alice.ID)
			}
			for range 5 {
				_ = tt.giveCode(a, s, password, "000000")
			}
			if err := tt.giveCode(a, s, password, rfcCode); !errors.Is(err, ErrTooManyAttempts) {
				t.Errorf("after 5 wrong codes: %v, want ErrTooManyAttempts", err)
			}
		})
	}
}

// TestPasswords_AtMaxLength checks that the longest password the rules
// allow can log in and confirm account changes.
func TestPasswords_AtMaxLength(t *testing.T) {
	a := newAccounts(t)
	_, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	long := strings.Repeat("p", auth.MaxPasswordLength)
	if err := a.ChangePassword(t.Context(), s, password, "", long); err != nil {
		t.Fatalf("ChangePassword to %d characters: %v", len(long), err)
	}
	mustLogin(t, a, "alice", long, "")
	if err := a.ChangePassword(t.Context(), s, long, "", password); err != nil {
		t.Errorf("ChangePassword confirmed with a %d-character password: %v", len(long), err)
	}
}

// TestLogin_TOTPFailsClosed checks that a login with the right password and
// code fails, and starts no session, when the TOTP step cannot be checked
// or stored.
func TestLogin_TOTPFailsClosed(t *testing.T) {
	tests := []struct {
		name    string
		setup   string
		wantErr error // nil means any error but ErrBadLogin
	}{
		{name: "stored secret corrupt", setup: `UPDATE users SET totp_secret = 'not base32!'`, wantErr: auth.ErrInvalidTOTPSecret},
		{name: "step not stored", setup: `CREATE TRIGGER fail BEFORE UPDATE OF totp_last_step ON users BEGIN SELECT RAISE(ABORT, 'disk full'); END`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAccounts(t)
			at(a, rfcTime)
			alice, password := mustCreate(t, a, "alice", false)
			withTOTP(t, a, alice.ID)
			if _, err := a.db.ExecContext(t.Context(), tt.setup); err != nil {
				t.Fatal(err)
			}
			_, _, err := a.Login(t.Context(), "alice", password, rfcCode, "10.0.0.1")
			if err == nil || errors.Is(err, ErrBadLogin) || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Errorf("Login: %v, want an error other than ErrBadLogin (%v)", err, tt.wantErr)
			}
			if got := sessionCount(t, a, alice.ID); got != "0" {
				t.Errorf("alice has %s sessions, want 0", got)
			}
		})
	}
}

// TestEnableTOTP_FirstSteps checks that set-up treats no step as used: at
// Unix time 59 the RFC 6238 code is step 1's.
func TestEnableTOTP_FirstSteps(t *testing.T) {
	a := newAccounts(t)
	at(a, time.Unix(59, 0))
	_, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	if _, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, "287082"); err != nil {
		t.Errorf("EnableTOTP with step 1's code: %v", err)
	}
}

// TestLogin_ConcurrentCodeReuse checks that two logins which read the user
// before either stored its code's step cannot both use one code: the
// second one's step update changes no row.
func TestLogin_ConcurrentCodeReuse(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	withTOTP(t, a, alice.ID)
	stale, found, err := a.credentials(t.Context(), "alice", true)
	if err != nil || !found {
		t.Fatalf("credentials: %v, %v", found, err)
	}
	mustLogin(t, a, "alice", password, rfcCode)
	if ok, err := a.checkLogin(t.Context(), stale, true, password, rfcCode); ok || err != nil {
		t.Errorf("checkLogin with the code another login used = %v, %v; want false, nil", ok, err)
	}
}

// TestChangePassword_TOTP checks that with two-factor login on, a password
// change needs a current, unused code as well as the password.
func TestChangePassword_TOTP(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	withTOTP(t, a, alice.ID)
	_, s := mustLogin(t, a, "alice", password, rfcEarlyCode)
	const next = "a much better password"
	hash := scalar(t, a.db, `SELECT password_hash FROM users WHERE id = ?`, alice.ID)

	for _, code := range []string{"", "000000", rfcEarlyCode} {
		if err := a.ChangePassword(t.Context(), s, password, code, next); !errors.Is(err, ErrWrongCode) {
			t.Errorf("ChangePassword with code %q: %v, want ErrWrongCode", code, err)
		}
	}
	if got := scalar(t, a.db, `SELECT password_hash FROM users WHERE id = ?`, alice.ID); got != hash {
		t.Fatal("a refused change changed the password")
	}
	if err := a.ChangePassword(t.Context(), s, password, rfcCode, next); err != nil {
		t.Fatalf("ChangePassword with a current code: %v", err)
	}
	if err := a.ChangePassword(t.Context(), s, next, rfcCode, password); !errors.Is(err, ErrWrongCode) {
		t.Errorf("ChangePassword reusing the code: %v, want ErrWrongCode", err)
	}
}

// TestChangePassword_KeepsTheLockout checks that a password change without
// the code does not clear failures counted against the user: otherwise a
// stolen session and password could guess codes without limit.
func TestChangePassword_KeepsTheLockout(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	withTOTP(t, a, alice.ID)
	_, s := mustLogin(t, a, "alice", password, rfcEarlyCode)
	for range 4 {
		_, _, _ = a.Login(t.Context(), "alice", password, "000000", "10.0.0.1")
	}
	_ = a.ChangePassword(t.Context(), s, password, "", password)
	if _, _, err := a.Login(t.Context(), "alice", password, rfcCode, "10.0.0.1"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("Login after four wrong codes and a password change: %v, want ErrTooManyAttempts", err)
	}
}

// TestEnableTOTP_KeepsTheLockout checks that turning TOTP on while it is
// already on fails before the code check and clears nothing: otherwise a
// stolen session and password could post their own secret and its code to
// reset the count of wrong codes, and guess without limit.
func TestEnableTOTP_KeepsTheLockout(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	withTOTP(t, a, alice.ID)
	_, s := mustLogin(t, a, "alice", password, rfcEarlyCode)
	for range 4 {
		_, _, _ = a.Login(t.Context(), "alice", password, "000000", "10.0.0.1")
	}
	if _, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, rfcCode); !errors.Is(err, ErrTOTPOn) {
		t.Fatalf("EnableTOTP while on: %v, want ErrTOTPOn", err)
	}
	if _, _, err := a.Login(t.Context(), "alice", password, rfcCode, "10.0.0.1"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("Login after four wrong codes and a refused TOTP set-up: %v, want ErrTooManyAttempts", err)
	}
}

// TestEnableTOTP_RefusesWhileOn checks the early refusal on its own: with
// TOTP on, any code, even a wrong one, gets ErrTOTPOn, not a code check.
func TestEnableTOTP_RefusesWhileOn(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	withTOTP(t, a, alice.ID)
	_, s := mustLogin(t, a, "alice", password, rfcEarlyCode)
	if _, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, "000000"); !errors.Is(err, ErrTOTPOn) {
		t.Errorf("EnableTOTP with a wrong code while on: %v, want ErrTOTPOn", err)
	}
}

// TestEnableTOTP_LostRace checks the late guard: when TOTP is turned on
// between the check and the update (here a trigger makes the update change
// no row), the set-up fails, stores nothing and clears no failures.
func TestEnableTOTP_LostRace(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	_, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	if _, err := a.db.ExecContext(t.Context(), `CREATE TRIGGER lose_race BEFORE UPDATE OF totp_secret ON users
		BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_, _, _ = a.Login(t.Context(), "alice", "wrong password", "", "10.0.0.1")
	}
	if _, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, rfcCode); !errors.Is(err, ErrTOTPOn) {
		t.Fatalf("EnableTOTP losing the race: %v, want ErrTOTPOn", err)
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM audit_log WHERE action = 'totp_on'`); got != "0" {
		t.Errorf("totp_on audit rows = %s, want 0", got)
	}
	_, _, _ = a.Login(t.Context(), "alice", "wrong password", "", "10.0.0.1")
	if _, _, err := a.Login(t.Context(), "alice", password, "", "10.0.0.1"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("Login after four wrong passwords and a lost set-up: %v, want ErrTooManyAttempts", err)
	}
}
