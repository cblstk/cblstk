package panel

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

const badRecoveryCode = "AAAA-AAAA-AAAA-AAAA"

// withRecovery creates user name, logs them in and turns two-factor login on
// at rfcTime, which makes the recovery codes it returns.
func withRecovery(t *testing.T, a *Accounts, name string) (s Session, password string, codes []string) {
	t.Helper()
	at(a, rfcTime)
	_, password = mustCreate(t, a, name, false)
	_, s = mustLogin(t, a, name, password, "")
	codes, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, rfcCode)
	if err != nil {
		t.Fatalf("EnableTOTP(%s): %v", name, err)
	}
	return s, password, codes
}

func codesLeft(t *testing.T, a *Accounts, s Session) int {
	t.Helper()
	n, err := a.RecoveryCodesLeft(t.Context(), s)
	if err != nil {
		t.Fatalf("RecoveryCodesLeft: %v", err)
	}
	return n
}

func TestRecoveryCode_LogsInOnce(t *testing.T) {
	a := newAccounts(t)
	s, password, codes := withRecovery(t, a, "alice")
	if len(codes) != 10 || codesLeft(t, a, s) != 10 {
		t.Fatalf("%d codes, %d left; want 10 of both", len(codes), codesLeft(t, a, s))
	}
	if got := scalar(t, a.db, `SELECT group_concat(hex(code_hash)) FROM recovery_codes`); strings.Contains(got, strings.ReplaceAll(codes[0], "-", "")) {
		t.Error("the database holds a code itself")
	}

	// A wrong password doesn't use the code up.
	if _, _, err := a.Login(t.Context(), "alice", "wrong password", codes[0], "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("a wrong password with a right code: %v, want ErrBadLogin", err)
	}
	mustLogin(t, a, "alice", password, strings.ToLower(strings.ReplaceAll(codes[0], "-", "")))
	if got := codesLeft(t, a, s); got != 9 {
		t.Errorf("%d codes left after using one, want 9", got)
	}
	if got := scalar(t, a.db, `SELECT group_concat(action) FROM (SELECT action FROM audit_log ORDER BY id DESC LIMIT 2)`); got != "login,recovery_code_used" {
		t.Errorf("last audit rows = %s, want the code's use, then the login", got)
	}
	for _, code := range []string{codes[0], badRecoveryCode} {
		if _, _, err := a.Login(t.Context(), "alice", password, code, "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
			t.Errorf("Login with %s: %v, want ErrBadLogin", code, err)
		}
	}
	mustLogin(t, a, "alice", password, codes[1])
}

func TestRecoveryCode_OfAnotherUser(t *testing.T) {
	a := newAccounts(t)
	_, _, codes := withRecovery(t, a, "alice")
	bob, password, _ := withRecovery(t, a, "bob")
	if _, _, err := a.Login(t.Context(), "bob", password, codes[0], "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("Login as bob with alice's code: %v, want ErrBadLogin", err)
	}
	if got := codesLeft(t, a, bob); got != 10 {
		t.Errorf("bob has %d codes left, want 10", got)
	}
}

// TestRecoveryCode_UsedByTwoRequestsAtOnce checks that only one of many
// requests with the same code gets past it.
func TestRecoveryCode_UsedByTwoRequestsAtOnce(t *testing.T) {
	a := newAccounts(t)
	s, _, codes := withRecovery(t, a, "alice")
	const requests = 8
	errs := make([]error, requests)
	var wg sync.WaitGroup
	for i := range requests {
		wg.Go(func() { errs[i] = a.checkCode(context.Background(), s.User, codes[0]) })
	}
	wg.Wait()
	passed := 0
	for _, err := range errs {
		if err == nil {
			passed++
		} else if !errors.Is(err, ErrWrongCode) {
			t.Errorf("checkCode: %v, want ErrWrongCode", err)
		}
	}
	if passed != 1 {
		t.Errorf("%d of %d requests used one code, want 1", passed, requests)
	}
}

func TestRecoveryCode_WrongOnesAreLimited(t *testing.T) {
	a := newAccounts(t)
	_, password, codes := withRecovery(t, a, "alice")
	for range 5 {
		_, _, _ = a.Login(t.Context(), "alice", password, badRecoveryCode, "10.0.0.1")
	}
	if _, _, err := a.Login(t.Context(), "alice", password, codes[0], "10.0.0.1"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("Login after five wrong recovery codes: %v, want ErrTooManyAttempts", err)
	}
}

// TestRecoveryCode_ConfirmsChanges checks that a recovery code stands in for
// the app's code in every account change, and that turning two-factor login
// off leaves no codes behind.
func TestRecoveryCode_ConfirmsChanges(t *testing.T) {
	a := newAccounts(t)
	s, password, codes := withRecovery(t, a, "alice")
	const next = "a much better password"
	if err := a.ChangePassword(t.Context(), s, password, codes[0], next); err != nil {
		t.Fatalf("ChangePassword with a recovery code: %v", err)
	}
	if err := a.DisableTOTP(t.Context(), s, next, codes[0]); !errors.Is(err, ErrWrongCode) {
		t.Errorf("DisableTOTP with a used code: %v, want ErrWrongCode", err)
	}
	if got := codesLeft(t, a, s); got != 9 {
		t.Fatalf("%d codes left, want 9: a refused change took one", got)
	}
	if err := a.DisableTOTP(t.Context(), s, next, codes[1]); err != nil {
		t.Fatalf("DisableTOTP with a recovery code: %v", err)
	}
	if got := codesLeft(t, a, s); got != 0 {
		t.Errorf("%d codes left with two-factor login off, want 0", got)
	}
	mustLogin(t, a, "alice", next, "")
}

func TestNewRecoveryCodes(t *testing.T) {
	a := newAccounts(t)
	s, password, old := withRecovery(t, a, "alice")
	for _, tt := range []struct {
		name, password, code string
		want                 error
	}{
		{name: "wrong password", password: "wrong password", code: old[0], want: ErrWrongPassword},
		{name: "wrong code", password: password, code: "000000", want: ErrWrongCode},
		{name: "the set-up code again", password: password, code: rfcCode, want: ErrWrongCode},
	} {
		if codes, err := a.NewRecoveryCodes(t.Context(), s, tt.password, tt.code); !errors.Is(err, tt.want) || codes != nil {
			t.Errorf("%s: %v, %v; want no codes and %v", tt.name, codes, err, tt.want)
		}
	}
	fresh, err := a.NewRecoveryCodes(t.Context(), s, password, old[0])
	if err != nil {
		t.Fatalf("NewRecoveryCodes: %v", err)
	}
	if len(fresh) != 10 || codesLeft(t, a, s) != 10 || slices.Contains(fresh, old[1]) {
		t.Errorf("%d new codes, %d left; want 10 of both, none of the old", len(fresh), codesLeft(t, a, s))
	}
	if got := scalar(t, a.db, `SELECT action FROM audit_log ORDER BY id DESC LIMIT 1`); got != "recovery_codes_new" {
		t.Errorf("last audit action = %q, want recovery_codes_new", got)
	}
	if _, _, err := a.Login(t.Context(), "alice", password, old[1], "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("Login with a code from before: %v, want ErrBadLogin", err)
	}
	mustLogin(t, a, "alice", password, fresh[1])
}

// TestNewRecoveryCodes_FromBefore: whoever had two-factor login on before
// there were recovery codes has none, and makes some with the app's code.
func TestNewRecoveryCodes_FromBefore(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	alice, password := mustCreate(t, a, "alice", false)
	_, s := mustLogin(t, a, "alice", password, "")
	if _, err := a.NewRecoveryCodes(t.Context(), s, password, rfcCode); !errors.Is(err, ErrTOTPOff) {
		t.Errorf("with two-factor login off: %v, want ErrTOTPOff", err)
	}
	withTOTP(t, a, alice.ID)
	if got := codesLeft(t, a, s); got != 0 {
		t.Errorf("%d codes, want none yet", got)
	}
	if codes, err := a.NewRecoveryCodes(t.Context(), s, password, rfcCode); err != nil || len(codes) != 10 {
		t.Errorf("NewRecoveryCodes: %d codes, %v; want 10", len(codes), err)
	}
}

func TestNewRecoveryCodes_CountsWrongCodes(t *testing.T) {
	a := newAccounts(t)
	s, password, codes := withRecovery(t, a, "alice")
	for range 5 {
		_, _ = a.NewRecoveryCodes(t.Context(), s, password, badRecoveryCode)
	}
	if _, err := a.NewRecoveryCodes(t.Context(), s, password, codes[0]); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("after five wrong codes: %v, want ErrTooManyAttempts", err)
	}
}

// TestEnableTOTP_NotWithARecoveryCode: only the app's code shows that the
// app has the key.
func TestEnableTOTP_NotWithARecoveryCode(t *testing.T) {
	a := newAccounts(t)
	s, password, codes := withRecovery(t, a, "alice")
	if err := a.DisableTOTP(t.Context(), s, password, codes[0]); err != nil {
		t.Fatal(err)
	}
	if made, err := a.EnableTOTP(t.Context(), s, password, rfcSecret, codes[1]); !errors.Is(err, ErrWrongCode) || made != nil {
		t.Errorf("EnableTOTP with an old recovery code: %v, %v; want ErrWrongCode", made, err)
	}
	if got := codesLeft(t, a, s); got != 0 {
		t.Errorf("%d codes left after a failed set-up, want 0", got)
	}
}

func TestResetTOTP_DeletesRecoveryCodes(t *testing.T) {
	a := newAccounts(t)
	alice, _, _ := withRecovery(t, a, "alice")
	bob, _, _ := withRecovery(t, a, "bob")
	if err := a.ResetTOTP(t.Context(), CLI, alice.User.ID); err != nil {
		t.Fatal(err)
	}
	if a, b := codesLeft(t, a, alice), codesLeft(t, a, bob); a != 0 || b != 10 {
		t.Errorf("alice has %d codes and bob %d after a reset of alice's, want 0 and 10", a, b)
	}
}

// TestRecoveryCode_FailsClosed checks that a code that can't be deleted
// doesn't log in.
func TestRecoveryCode_FailsClosed(t *testing.T) {
	a := newAccounts(t)
	s, password, codes := withRecovery(t, a, "alice")
	before := sessionCount(t, a, s.User.ID)
	if _, err := a.db.ExecContext(t.Context(), `CREATE TRIGGER fail BEFORE DELETE ON recovery_codes BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Login(t.Context(), "alice", password, codes[0], "10.0.0.1"); err == nil || errors.Is(err, ErrBadLogin) {
		t.Errorf("Login: %v, want an error other than ErrBadLogin", err)
	}
	if got := sessionCount(t, a, s.User.ID); got != before {
		t.Errorf("%s sessions, want still %s", got, before)
	}
}
