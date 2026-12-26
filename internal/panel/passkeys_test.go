package panel

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/auth/authtest"
)

const panelOrigin = "https://panel.example"

func passkeySite(t *testing.T) auth.PasskeyOrigin {
	t.Helper()
	site, ok := auth.ParsePasskeyOrigin(panelOrigin)
	if !ok {
		t.Fatal("no passkeys at " + panelOrigin)
	}
	return site
}

// passkeyUser creates user name and gives them a session, without the cost
// of a login.
func passkeyUser(t *testing.T, a *Accounts, name string) (Session, string) {
	t.Helper()
	u, password := mustCreate(t, a, name, false)
	return sessionOf(t, a, u), password
}

func sessionOf(t *testing.T, a *Accounts, u User) Session {
	t.Helper()
	token, err := a.startSession(t.Context(), u, "", func(context.Context, *sql.Tx) error { return nil })
	if err != nil {
		t.Fatalf("startSession: %v", err)
	}
	return Session{User: u, tokenHash: string(auth.HashToken(token))}
}

// addPasskey adds a passkey called name for s's user and returns the device
// that holds it.
func addPasskey(t *testing.T, a *Accounts, s Session, password, name string) *authtest.Authenticator {
	t.Helper()
	device := authtest.New(panelOrigin)
	device.Synced = true
	if err := a.AddPasskey(t.Context(), s, newPasskeyAnswer(t, a, s, password, name, device)); err != nil {
		t.Fatalf("AddPasskey: %v", err)
	}
	return device
}

func newPasskeyAnswer(t *testing.T, a *Accounts, s Session, password, name string, device *authtest.Authenticator) []byte {
	t.Helper()
	options, err := a.BeginPasskey(t.Context(), s, passkeySite(t), password, "", name)
	if err != nil {
		t.Fatalf("BeginPasskey: %v", err)
	}
	answer, err := device.Create(options)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func loginAnswer(t *testing.T, a *Accounts, device *authtest.Authenticator) []byte {
	t.Helper()
	options, err := a.BeginPasskeyLogin(passkeySite(t), "10.0.0.1")
	if err != nil {
		t.Fatalf("BeginPasskeyLogin: %v", err)
	}
	answer, err := device.Get(options)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func parsedLogin(t *testing.T, a *Accounts, device *authtest.Authenticator) auth.PasskeyLoginAnswer {
	t.Helper()
	answer, err := auth.ParsePasskeyLogin(loginAnswer(t, a, device))
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func lastAudit(t *testing.T, a *Accounts) string {
	t.Helper()
	return scalar(t, a.db, `SELECT coalesce(user_id, '') || '|' || action || '|' || detail FROM audit_log ORDER BY id DESC LIMIT 1`)
}

func passkeyNames(t *testing.T, a *Accounts, s Session) string {
	t.Helper()
	list, err := a.Passkeys(t.Context(), s)
	if err != nil {
		t.Fatalf("Passkeys: %v", err)
	}
	var names []string
	for _, k := range list {
		names = append(names, k.Name)
	}
	return strings.Join(names, ",")
}

func TestPasskey_AddLogInRemove(t *testing.T) {
	a := newAccounts(t)
	added := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	at(a, added)
	s, password := passkeyUser(t, a, "alice")
	device := addPasskey(t, a, s, password, "  My phone ")
	if got := lastAudit(t, a); got != "1|passkey_add|My phone" {
		t.Errorf("last audit row = %q, want the new passkey", got)
	}
	list, err := a.Passkeys(t.Context(), s)
	if want := (Passkey{ID: 1, Name: "My phone", Added: added}); err != nil || len(list) != 1 || list[0] != want {
		t.Fatalf("Passkeys = %+v, %v; want %+v, never used", list, err, want)
	}

	at(a, added.Add(time.Hour))
	token, logged, err := a.PasskeyLogin(t.Context(), loginAnswer(t, a, device))
	if err != nil || logged.User != s.User {
		t.Fatalf("PasskeyLogin = %+v, %v; want alice", logged.User, err)
	}
	if got, err := a.Session(t.Context(), token); err != nil || got.User != s.User {
		t.Errorf("Session(passkey login's token) = %+v, %v; want alice", got.User, err)
	}
	if got := lastAudit(t, a); got != "1|login|passkey My phone" {
		t.Errorf("last audit row = %q, want alice's login by passkey", got)
	}
	if list, _ := a.Passkeys(t.Context(), s); len(list) != 1 || !list[0].LastUsed.Equal(added.Add(time.Hour)) {
		t.Errorf("Passkeys after the login = %+v, want it used an hour after it was added", list)
	}

	// Removing it takes the password, and ends the session it started.
	if err := a.RemovePasskey(t.Context(), s, 1, "wrong password", ""); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("RemovePasskey with a wrong password: %v, want ErrWrongPassword", err)
	}
	answer := loginAnswer(t, a, device)
	if err := a.RemovePasskey(t.Context(), s, 1, password, ""); err != nil {
		t.Fatalf("RemovePasskey: %v", err)
	}
	if got := lastAudit(t, a); got != "1|passkey_remove|My phone" {
		t.Errorf("last audit row = %q, want the removed passkey", got)
	}
	if _, err := a.Session(t.Context(), token); !errors.Is(err, ErrNoSession) {
		t.Errorf("the session of the removed passkey: %v, want ErrNoSession", err)
	}
	if got := sessionCount(t, a, s.User.ID); got != "1" {
		t.Errorf("alice has %s sessions, want the one that removed the passkey", got)
	}
	if _, _, err := a.PasskeyLogin(t.Context(), answer); !errors.Is(err, ErrBadLogin) {
		t.Errorf("login with a removed passkey: %v, want ErrBadLogin", err)
	}
	if got := lastAudit(t, a); got != "|login_failed|passkey" {
		t.Errorf("last audit row = %q, want nobody's failed login", got)
	}
	if err := a.RemovePasskey(t.Context(), s, 1, password, ""); !errors.Is(err, ErrPasskeyNotFound) {
		t.Errorf("RemovePasskey again: %v, want ErrPasskeyNotFound", err)
	}
}

func TestPasskeyLogin_Refuses(t *testing.T) {
	a := newAccounts(t)
	s, password := passkeyUser(t, a, "alice")
	device := addPasskey(t, a, s, password, "phone")
	honest := *device
	disable := func(t *testing.T, disabled int) {
		if _, err := a.db.ExecContext(t.Context(), `UPDATE users SET disabled = ? WHERE id = ?`, disabled, s.User.ID); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name  string
		setup func(*testing.T)
	}{
		{name: "another origin", setup: func(*testing.T) { device.Origin = "https://evil.example" }},
		{name: "no PIN or fingerprint", setup: func(*testing.T) { device.UserVerified = false }},
		{name: "a bad signature", setup: func(*testing.T) { device.NewKey() }},
		{name: "another user's", setup: func(*testing.T) { device.UserHandle = []byte{0, 0, 0, 0, 0, 0, 0, 2} }},
		{name: "a disabled user", setup: func(t *testing.T) { disable(t, 1) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.setup(t)
			defer func() { *device = honest; disable(t, 0) }()
			token, got, err := a.PasskeyLogin(t.Context(), loginAnswer(t, a, device))
			if !errors.Is(err, ErrBadLogin) || token != "" || got != (Session{}) {
				t.Errorf("PasskeyLogin = %q, %+v, %v; want ErrBadLogin and nothing else", token, got, err)
			}
			if got := lastAudit(t, a); got != "1|login_failed|passkey" {
				t.Errorf("last audit row = %q, want alice's failed login", got)
			}
		})
	}
	// What answers no challenge is not limited, so it must not fill the log.
	rows := scalar(t, a.db, `SELECT count(*) FROM audit_log`)
	if _, _, err := a.PasskeyLogin(t.Context(), []byte("{}")); !errors.Is(err, ErrBadLogin) {
		t.Errorf("PasskeyLogin({}): %v, want ErrBadLogin", err)
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM audit_log`); got != rows {
		t.Errorf("%s audit rows after an unreadable answer, want still %s", got, rows)
	}
	if _, _, err := a.PasskeyLogin(t.Context(), loginAnswer(t, a, device)); err != nil {
		t.Errorf("PasskeyLogin with nothing wrong: %v", err)
	}
}

func TestPasskeyLogin_Counter(t *testing.T) {
	a := newAccounts(t)
	s, password := passkeyUser(t, a, "alice")
	device := addPasskey(t, a, s, password, "key")
	for _, step := range []struct {
		counter uint32
		wantErr error
	}{{counter: 7}, {counter: 7, wantErr: ErrBadLogin}, {counter: 6, wantErr: ErrBadLogin}, {counter: 0, wantErr: ErrBadLogin}, {counter: 8}} {
		device.Counter = step.counter
		if _, _, err := a.PasskeyLogin(t.Context(), loginAnswer(t, a, device)); !errors.Is(err, step.wantErr) {
			t.Errorf("login with counter %d: %v, want %v", step.counter, err, step.wantErr)
		}
	}
}

// TestPasskeyRequests_WorkOnce checks that no answer works twice, late, or
// for a request the panel never made.
func TestPasskeyRequests_WorkOnce(t *testing.T) {
	a := newAccounts(t)
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	at(a, start)
	s, password := passkeyUser(t, a, "alice")
	device := authtest.New(panelOrigin)
	answer := newPasskeyAnswer(t, a, s, password, "phone", device)
	late := newPasskeyAnswer(t, a, s, password, "late", authtest.New(panelOrigin))
	if err := a.AddPasskey(t.Context(), s, answer); err != nil {
		t.Fatalf("AddPasskey: %v", err)
	}
	if err := a.AddPasskey(t.Context(), s, answer); !errors.Is(err, ErrPasskeyExpired) {
		t.Errorf("the same new passkey again: %v, want ErrPasskeyExpired", err)
	}

	answer = loginAnswer(t, a, device)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = a.PasskeyLogin(context.Background(), answer) })
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrPasskeyExpired) {
			t.Errorf("a login that came second: %v, want ErrPasskeyExpired", err)
		}
	}
	if won != 1 {
		t.Errorf("%d logins with one answer, want 1", won)
	}

	inTime, tooLate := loginAnswer(t, a, device), loginAnswer(t, a, device)
	at(a, start.Add(auth.PasskeyTimeout-time.Second))
	if _, _, err := a.PasskeyLogin(t.Context(), inTime); err != nil {
		t.Errorf("a login in the last second: %v", err)
	}
	at(a, start.Add(auth.PasskeyTimeout))
	if _, _, err := a.PasskeyLogin(t.Context(), tooLate); !errors.Is(err, ErrPasskeyExpired) {
		t.Errorf("a login too late: %v, want ErrPasskeyExpired", err)
	}
	if err := a.AddPasskey(t.Context(), s, late); !errors.Is(err, ErrPasskeyExpired) {
		t.Errorf("a new passkey too late: %v, want ErrPasskeyExpired", err)
	}
}

func TestAddPasskey_Refuses(t *testing.T) {
	a := newAccounts(t)
	s, password := passkeyUser(t, a, "alice")
	device := authtest.New(panelOrigin)

	t.Run("the browser's lie", func(t *testing.T) {
		liar := authtest.New("https://evil.example")
		if err := a.AddPasskey(t.Context(), s, newPasskeyAnswer(t, a, s, password, "x", liar)); !errors.Is(err, auth.ErrBadPasskey) {
			t.Errorf("AddPasskey from another origin: %v, want ErrBadPasskey", err)
		}
		if err := a.AddPasskey(t.Context(), s, []byte("{}")); !errors.Is(err, auth.ErrBadPasskey) {
			t.Errorf("AddPasskey({}): %v, want ErrBadPasskey", err)
		}
	})
	t.Run("another session", func(t *testing.T) {
		other := sessionOf(t, a, s.User)
		if err := a.AddPasskey(t.Context(), other, newPasskeyAnswer(t, a, s, password, "x", device)); !errors.Is(err, ErrPasskeyExpired) {
			t.Errorf("AddPasskey begun in another session: %v, want ErrPasskeyExpired", err)
		}
	})
	t.Run("one that is there", func(t *testing.T) {
		if err := a.AddPasskey(t.Context(), s, newPasskeyAnswer(t, a, s, password, "first", device)); err != nil {
			t.Fatal(err)
		}
		if err := a.AddPasskey(t.Context(), s, newPasskeyAnswer(t, a, s, password, "second", device)); !errors.Is(err, ErrPasskeyKnown) {
			t.Errorf("AddPasskey twice: %v, want ErrPasskeyKnown", err)
		}
	})
	t.Run("after a reset", func(t *testing.T) {
		// The request reached the panel just before the reset ended its session.
		answer := newPasskeyAnswer(t, a, s, password, "x", authtest.New(panelOrigin))
		if _, err := a.ResetPassword(t.Context(), CLI, s.User.ID); err != nil {
			t.Fatal(err)
		}
		if err := a.AddPasskey(t.Context(), s, answer); !errors.Is(err, ErrNoSession) {
			t.Errorf("AddPasskey after a reset: %v, want ErrNoSession", err)
		}
	})
	if got := passkeyNames(t, a, s); got != "" {
		t.Errorf("alice's passkeys = %q, want none: the reset removes the first", got)
	}
}

func TestBeginPasskey_Refuses(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	s, password := passkeyUser(t, a, "alice")
	withTOTP(t, a, s.User.ID)
	tests := []struct {
		name                         string
		givePass, giveCode, giveName string
		want                         error
	}{
		{name: "wrong password", givePass: "wrong password", giveCode: rfcCode, giveName: "phone", want: ErrWrongPassword},
		{name: "no code", givePass: password, giveName: "phone", want: ErrWrongCode},
		{name: "no name", givePass: password, giveCode: rfcCode, giveName: " ", want: ErrPasskeyName},
		{name: "name too long", givePass: password, giveCode: rfcCode, giveName: strings.Repeat("é", 65), want: ErrPasskeyName},
		{name: "line break in the name", givePass: password, giveCode: rfcCode, giveName: "a\nb", want: ErrPasskeyName},
		{name: "name not UTF-8", givePass: password, giveCode: rfcCode, giveName: "a\xff", want: ErrPasskeyName},
		{name: "nothing wrong", givePass: password, giveCode: rfcCode, giveName: strings.Repeat("é", 64)}, // after the refusals: they used no code up
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options, err := a.BeginPasskey(t.Context(), s, passkeySite(t), tt.givePass, tt.giveCode, tt.giveName)
			if !errors.Is(err, tt.want) || (options == "") != (tt.want != nil) {
				t.Errorf("BeginPasskey = %q, %v; want %v", options, err, tt.want)
			}
		})
	}
	if err := a.RemovePasskey(t.Context(), s, 1, password, ""); !errors.Is(err, ErrWrongCode) {
		t.Errorf("RemovePasskey without a code: %v, want ErrWrongCode", err)
	}
}

func TestPasskeys_OfAnotherUser(t *testing.T) {
	a := newAccounts(t)
	alice, password := passkeyUser(t, a, "alice")
	bob, bobs := passkeyUser(t, a, "bob")
	addPasskey(t, a, alice, password, "alice's")
	if got := passkeyNames(t, a, bob); got != "" {
		t.Errorf("bob sees the passkeys %q", got)
	}
	if err := a.RemovePasskey(t.Context(), bob, 1, bobs, ""); !errors.Is(err, ErrPasskeyNotFound) {
		t.Errorf("bob removes alice's passkey: %v, want ErrPasskeyNotFound", err)
	}
	if got := passkeyNames(t, a, alice); got != "alice's" {
		t.Errorf("alice's passkeys = %q, want the one she added", got)
	}
}

// TestPasskeyLogin_ChangedMeanwhile checks that a passkey starts no session if
// it was used with the same counter, or removed, while it was being checked:
// the removal has just ended the sessions.
func TestPasskeyLogin_ChangedMeanwhile(t *testing.T) {
	a := newAccounts(t)
	s, password := passkeyUser(t, a, "alice")
	device := addPasskey(t, a, s, password, "phone")
	device.Counter = 1
	first, err1 := a.checkPasskey(t.Context(), parsedLogin(t, a, device))
	copied, err2 := a.checkPasskey(t.Context(), parsedLogin(t, a, device))
	if err := errors.Join(err1, err2); err != nil {
		t.Fatalf("checkPasskey: %v", err)
	}
	if _, err := a.startSession(t.Context(), first.user, "passkey", first.use(a.now())); err != nil {
		t.Errorf("startSession: %v", err)
	}
	if _, err := a.startSession(t.Context(), copied.user, "passkey", copied.use(a.now())); !errors.Is(err, ErrBadLogin) {
		t.Errorf("startSession with a counter used meanwhile: %v, want ErrBadLogin", err)
	}
	device.Counter = 2
	k, err := a.checkPasskey(t.Context(), parsedLogin(t, a, device))
	if err != nil {
		t.Fatalf("checkPasskey: %v", err)
	}
	if err := a.RemovePasskey(t.Context(), s, k.id, password, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.startSession(t.Context(), k.user, "passkey", k.use(a.now())); !errors.Is(err, ErrBadLogin) {
		t.Errorf("startSession after the removal: %v, want ErrBadLogin", err)
	}
	if got := sessionCount(t, a, s.User.ID); got != "1" {
		t.Errorf("alice has %s sessions, want the one that removed the passkey", got)
	}
}

// TestPasskeyLogin_Limited checks that passkey logins count against the
// client's address and nothing else: whoever locks a username with wrong
// passwords doesn't keep its owner's passkey out.
func TestPasskeyLogin_Limited(t *testing.T) {
	a := newAccounts(t)
	s, password := passkeyUser(t, a, "alice")
	device := addPasskey(t, a, s, password, "phone")
	for a.limiter.Allow("alice", "10.0.0.9") {
		continue // locks alice
	}
	if _, _, err := a.PasskeyLogin(t.Context(), loginAnswer(t, a, device)); err != nil {
		t.Errorf("passkey login with the username locked: %v", err)
	}
	if a.limiter.Allow("alice", "10.0.0.8") {
		t.Error("a passkey login unlocked the username")
	}
	var err error
	for range 20 {
		_, err = a.BeginPasskeyLogin(passkeySite(t), "10.0.0.1") // one was used above
	}
	if !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("the 21st passkey login in a minute: %v, want ErrTooManyAttempts", err)
	}
	if _, err := a.BeginPasskeyLogin(passkeySite(t), "10.0.0.2"); err != nil {
		t.Errorf("a passkey login from another address: %v", err)
	}
}

func TestPending(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var p pending[int]
	for i := range maxPending + 1 {
		p.put(string(rune('a'+i)), i, now, now.Add(time.Hour+time.Duration(i)))
	}
	if len(p.entries) != maxPending {
		t.Errorf("%d entries kept, want at most %d", len(p.entries), maxPending)
	}
	if _, ok := p.take("a", now); ok {
		t.Error("the oldest entry is still there")
	}
	if v, ok := p.take("b", now); !ok || v != 1 {
		t.Errorf("take(b) = %d, %v; want 1", v, ok)
	}
	if _, ok := p.take("b", now); ok {
		t.Error("an entry can be taken twice")
	}
	later := now.Add(2 * time.Hour)
	p.put("new", 1, later, later.Add(time.Hour))
	if len(p.entries) != 1 {
		t.Errorf("%d entries kept after the others expired, want the new one", len(p.entries))
	}
}
