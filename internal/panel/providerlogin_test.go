package panel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc/oidctest"
)

const providerCallback = "https://panel.example/callback"

// comeBack is what a browser that was sent to brings back from fake.
func comeBack(t *testing.T, fake *oidctest.Provider, provider int64, to ToProvider) FromProvider {
	t.Helper()
	back, err := fake.LogIn(to.URL)
	if err != nil {
		t.Fatalf("at the provider: %v", err)
	}
	return FromProvider{Provider: provider, State: back.Get("state"), Code: back.Get("code"), Browser: to.Browser}
}

// fromLogin begins a login with provider and has fake's user agree.
func fromLogin(t *testing.T, a *Accounts, fake *oidctest.Provider, provider int64) FromProvider {
	t.Helper()
	to, err := a.BeginProviderLogin(t.Context(), provider, providerCallback, "10.0.0.1")
	if err != nil {
		t.Fatalf("BeginProviderLogin: %v", err)
	}
	return comeBack(t, fake, provider, to)
}

// fromLink begins a link of s's user and has fake's user agree.
func fromLink(t *testing.T, a *Accounts, fake *oidctest.Provider, provider int64, s Session, password string) FromProvider {
	t.Helper()
	to, err := a.BeginLink(t.Context(), s, provider, password, "", providerCallback)
	if err != nil {
		t.Fatalf("BeginLink: %v", err)
	}
	if to.Provider == "" {
		t.Error("BeginLink doesn't say what the provider is called")
	}
	return comeBack(t, fake, provider, to)
}

// mustLink links s's user to sub at fake.
func mustLink(t *testing.T, a *Accounts, fake *oidctest.Provider, provider int64, s Session, password, sub string) {
	t.Helper()
	fake.Subject = sub
	if _, err := a.AnswerFromProvider(t.Context(), fromLink(t, a, fake, provider, s, password), s); err != nil {
		t.Fatalf("link %s: %v", s.User.Username, err)
	}
}

func userNames(t *testing.T, a *Accounts) string {
	t.Helper()
	return scalar(t, a.db, `SELECT group_concat(username) FROM (SELECT username FROM users ORDER BY id)`)
}

func TestProviderLogin_FirstMakesAccount(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	makeAccounts(t, a, 1, true)
	fake.Username = "Alice.With-A_Name.That.Is.Too.Long.For.Us"
	name := "alice.with-a_name.that.is.too.lo"

	first, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{})
	want := User{ID: 1, Username: name, NoPassword: true}
	if err != nil || first.Session.User != want || first.Provider != "Forgejo" || first.Linking {
		t.Fatalf("AnswerFromProvider = %+v, %v; want a login of %+v", first, err, want)
	}
	if got, err := a.Session(t.Context(), first.Token); err != nil || got.User != want {
		t.Errorf("Session(its token) = %+v, %v; want %+v", got.User, err, want)
	}
	if got := scalar(t, a.db, `SELECT group_concat(coalesce(user_id, '') || '|' || action || '|' || detail, ' / ') FROM audit_log WHERE user_id = 1`); got !=
		"1|user_add|"+name+", by provider Forgejo / 1|login|provider Forgejo" {
		t.Errorf("audit rows = %q, want the new user and the login", got)
	}

	// Known by the subject from then on, whatever their name is.
	fake.Username = "renamed"
	second, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{})
	if err != nil || second.Session.User != want {
		t.Errorf("the second login = %+v, %v; want %+v", second.Session.User, err, want)
	}
	if got := userNames(t, a); got != name {
		t.Errorf("users = %q, want one", got)
	}
	links, err := a.ProviderLinks(t.Context(), second.Session)
	if err != nil || fmt.Sprint(links) != "[{1 Forgejo true renamed}]" {
		t.Errorf("ProviderLinks = %v, %v; want the link with the name of today", links, err)
	}
}

func TestProviderLogin_NoAccount(t *testing.T) {
	a := newAccounts(t)
	mustCreate(t, a, "alice", true)
	fakes := addProviders(t, a, "Forgejo", "Codeberg")
	bob, password := passkeyUser(t, a, "bob")
	mustLink(t, a, fakes[1], 2, bob, password, "7")
	tests := []struct {
		name     string
		makes    bool
		username string
		want     error
	}{
		{"makes none", false, "carol", ErrNotLinked},
		{"the username of an admin", true, "Alice", ErrUsernameTaken},
		{"no username", true, "", ErrInvalidUsername},
		{"a username that can't be one", true, "a b", ErrInvalidUsername},
		{"a username cut inside a letter", true, strings.Repeat("a", 31) + "é", ErrInvalidUsername},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			makeAccounts(t, a, 1, tt.makes)
			fakes[0].Subject, fakes[0].Username = "7", tt.username // bob's at the other provider
			got, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fakes[0], 1), Session{})
			if !errors.Is(err, tt.want) || got != (ProviderAnswer{Provider: "Forgejo"}) {
				t.Errorf("AnswerFromProvider = %+v, %v; want %v", got, err, tt.want)
			}
			if got := lastAudit(t, a); got != "|login_failed|provider Forgejo" {
				t.Errorf("last audit row = %q, want a failed login", got)
			}
			if got := userNames(t, a); got != "alice,bob" {
				t.Errorf("users = %q, want no new one", got)
			}
			if got := scalar(t, a.db, `SELECT count(*) FROM oidc_links`); got != "1" {
				t.Errorf("%s links, want bob's alone", got)
			}
		})
	}
}

func TestProviderLogin_FirstTwiceAtOnce(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	makeAccounts(t, a, 1, true)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		from := fromLogin(t, a, fake, 1)
		wg.Go(func() { _, errs[i] = a.AnswerFromProvider(context.Background(), from, Session{}) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Errorf("logins at once: %v", err)
	}
	if got := userNames(t, a); got != "alice" {
		t.Errorf("users = %q, want one", got)
	}
}

func TestProviderLogin_Refuses(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	alice, password := passkeyUser(t, a, "alice")
	mustLink(t, a, fake, 1, alice, password, "42")
	id := alice.User.ID

	fake.UserInfo = func(claims map[string]any) { claims["sub"] = "43" }
	if _, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{}); !errors.Is(err, ErrBadLogin) {
		t.Errorf("a login that proves nothing: %v, want ErrBadLogin", err)
	}
	if got := lastAudit(t, a); got != "|login_failed|provider Forgejo" {
		t.Errorf("last audit row = %q, want a failed login", got)
	}
	fake.UserInfo = nil

	if err := a.SetDisabled(t.Context(), CLI, id, true); err != nil {
		t.Fatal(err)
	}
	if got, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{}); !errors.Is(err, ErrBadLogin) || got.Token != "" || got.Session != (Session{}) {
		t.Errorf("a disabled user = %+v, %v; want ErrBadLogin", got, err)
	}
	if got := lastAudit(t, a); got != fmt.Sprintf("%d|login_failed|provider Forgejo", id) {
		t.Errorf("last audit row = %q, want alice's failed login", got)
	}
	if err := a.SetDisabled(t.Context(), CLI, id, false); err != nil {
		t.Fatal(err)
	}

	// Not reached is not refused.
	from := fromLogin(t, a, fake, 1)
	fake.Instead["/.well-known/openid-configuration"] = http.NotFound
	rows := scalar(t, a.db, `SELECT count(*) FROM audit_log`)
	if _, err := a.AnswerFromProvider(t.Context(), from, Session{}); !errors.Is(err, oidc.ErrUnavailable) {
		t.Errorf("AnswerFromProvider without the provider: %v, want ErrUnavailable", err)
	}
	if _, err := a.BeginProviderLogin(t.Context(), 1, providerCallback, "10.0.0.1"); !errors.Is(err, oidc.ErrUnavailable) {
		t.Errorf("BeginProviderLogin without the provider: %v, want ErrUnavailable", err)
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM audit_log`); got != rows {
		t.Errorf("%s audit rows, want still %s", got, rows)
	}
	if _, err := a.BeginProviderLogin(t.Context(), 9, providerCallback, "10.0.0.1"); !errors.Is(err, ErrProviderNotFound) {
		t.Errorf("BeginProviderLogin with no such provider: %v, want ErrProviderNotFound", err)
	}
}

// TestFromProvider_WorksOnce checks that what a browser brings back is good
// once, in time, in the browser it was for and from the provider it went to.
func TestFromProvider_WorksOnce(t *testing.T) {
	a := newAccounts(t)
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	at(a, start)
	fakes := addProviders(t, a, "Forgejo", "Codeberg")
	makeAccounts(t, a, 1, true)
	makeAccounts(t, a, 2, true)
	expired := func(what string, from FromProvider) {
		t.Helper()
		if got, err := a.AnswerFromProvider(t.Context(), from, Session{}); !errors.Is(err, ErrProviderExpired) || got.Token != "" {
			t.Errorf("%s: %+v, %v; want ErrProviderExpired", what, got, err)
		}
	}
	expired("nothing", FromProvider{Provider: 1})
	expired("a made-up state", FromProvider{Provider: 1, State: "x", Browser: "x", Code: "x"})

	from := fromLogin(t, a, fakes[0], 1)
	for _, browser := range []string{"", "other"} {
		other := from
		other.Browser = browser
		expired("another browser", other)
	}
	if _, err := a.AnswerFromProvider(t.Context(), from, Session{}); err != nil {
		t.Errorf("the right browser, after another: %v", err)
	}
	expired("a second time", from)

	elsewhere := fromLogin(t, a, fakes[0], 1)
	elsewhere.Provider = 2
	expired("at another provider's address", elsewhere)

	inTime, tooLate := fromLogin(t, a, fakes[0], 1), fromLogin(t, a, fakes[0], 1)
	at(a, start.Add(ProviderTimeout-time.Second))
	if _, err := a.AnswerFromProvider(t.Context(), inTime, Session{}); err != nil {
		t.Errorf("in the last second: %v", err)
	}
	at(a, start.Add(ProviderTimeout))
	expired("too late", tooLate)

	refused := fromLogin(t, a, fakes[0], 1)
	refused.Code = ""
	if _, err := a.AnswerFromProvider(t.Context(), refused, Session{}); !errors.Is(err, ErrBadLogin) {
		t.Errorf("without a code: %v, want ErrBadLogin", err)
	}
}

func TestLink(t *testing.T) {
	a := newAccounts(t)
	at(a, rfcTime)
	fake := addProviders(t, a, "Forgejo")[0]
	s, password := passkeyUser(t, a, "alice")
	withTOTP(t, a, s.User.ID)
	begin := func(password, code string) (ToProvider, error) {
		return a.BeginLink(t.Context(), s, 1, password, code, providerCallback)
	}
	if to, err := begin("wrong password", rfcCode); !errors.Is(err, ErrWrongPassword) || to != (ToProvider{}) {
		t.Errorf("BeginLink with a wrong password = %+v, %v; want ErrWrongPassword", to, err)
	}
	if to, err := begin(password, ""); !errors.Is(err, ErrWrongCode) || to != (ToProvider{}) {
		t.Errorf("BeginLink without a code = %+v, %v; want ErrWrongCode", to, err)
	}
	to, err := begin(password, rfcCode)
	if err != nil {
		t.Fatalf("BeginLink: %v", err)
	}
	if links, err := a.ProviderLinks(t.Context(), s); err != nil || fmt.Sprint(links) != "[{1 Forgejo false }]" {
		t.Errorf("ProviderLinks before = %v, %v; want none linked", links, err)
	}
	fake.Username = "Ali\nce"
	got, err := a.AnswerFromProvider(t.Context(), comeBack(t, fake, 1, to), s)
	if err != nil || got != (ProviderAnswer{Provider: "Forgejo", Linking: true}) {
		t.Fatalf("AnswerFromProvider = %+v, %v; want a link", got, err)
	}
	if got, want := lastAudit(t, a), fmt.Sprintf("%d|link_add|Forgejo: Alice", s.User.ID); got != want {
		t.Errorf("last audit row = %q, want %q", got, want)
	}
	if links, err := a.ProviderLinks(t.Context(), s); err != nil || fmt.Sprint(links) != "[{1 Forgejo true Alice}]" {
		t.Errorf("ProviderLinks after = %v, %v; want Alice linked", links, err)
	}
	if list, _, err := a.LoginProviders(t.Context(), CLI); err != nil || list[0].Links != 1 {
		t.Errorf("LoginProviders = %+v, %v; want one link", list, err)
	}

	// No code from then on: the provider decides.
	logged, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{})
	if err != nil || logged.Session.User.ID != s.User.ID {
		t.Errorf("login after the link = %+v, %v; want alice", logged.Session.User, err)
	}
	if err := a.Unlink(t.Context(), s, 1, password, ""); !errors.Is(err, ErrWrongCode) {
		t.Errorf("Unlink without a code: %v, want ErrWrongCode", err)
	}
}

func TestLink_Refuses(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	alice, password := passkeyUser(t, a, "alice")
	bob, bobs := passkeyUser(t, a, "bob")
	refused := func(what string, from FromProvider, current Session, want error) {
		t.Helper()
		if got, err := a.AnswerFromProvider(t.Context(), from, current); !errors.Is(err, want) || !got.Linking || got.Token != "" {
			t.Errorf("%s: %+v, %v; want %v", what, got, err, want)
		}
	}
	refused("another user's session", fromLink(t, a, fake, 1, alice, password), bob, ErrProviderExpired)
	refused("another session of hers", fromLink(t, a, fake, 1, alice, password), sessionOf(t, a, alice.User), ErrProviderExpired)
	refused("no session", fromLink(t, a, fake, 1, alice, password), Session{}, ErrProviderExpired)
	fake.IDToken = func(claims map[string]any) { claims["nonce"] = "x" }
	refused("a login that proves nothing", fromLink(t, a, fake, 1, alice, password), alice, oidc.ErrRefused)
	fake.IDToken = nil

	mustLink(t, a, fake, 1, alice, password, "42")
	refused("someone else's account", fromLink(t, a, fake, 1, bob, bobs), bob, ErrLinkTaken)
	fake.Subject = "43"
	refused("a second account", fromLink(t, a, fake, 1, alice, password), alice, ErrLinked)

	// The browser came back just before the reset ended its session.
	from := fromLink(t, a, fake, 1, bob, bobs)
	if _, err := a.ResetPassword(t.Context(), CLI, bob.User.ID); err != nil {
		t.Fatal(err)
	}
	refused("after a reset", from, bob, ErrNoSession)
	if got := scalar(t, a.db, `SELECT group_concat(user_id || ' is ' || sub) FROM oidc_links`); got != fmt.Sprintf("%d is 42", alice.User.ID) {
		t.Errorf("links = %q, want alice's alone", got)
	}
}

// TestProviderLogin_NeverLinks checks that a login, which needs no password,
// links nothing to the user who is logged in in that browser.
func TestProviderLogin_NeverLinks(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	alice, _ := passkeyUser(t, a, "alice")
	if got, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), alice); !errors.Is(err, ErrNotLinked) || got.Linking {
		t.Errorf("AnswerFromProvider = %+v, %v; want ErrNotLinked", got, err)
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM oidc_links`); got != "0" {
		t.Errorf("%s links, want none", got)
	}
}

func TestUnlink(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	s, password := passkeyUser(t, a, "alice")
	mustLink(t, a, fake, 1, s, password, "42")
	logged, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{})
	if err != nil {
		t.Fatalf("AnswerFromProvider: %v", err)
	}
	if err := a.Unlink(t.Context(), s, 1, "wrong password", ""); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("Unlink with a wrong password: %v, want ErrWrongPassword", err)
	}
	if err := a.Unlink(t.Context(), s, 1, password, ""); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if got := lastAudit(t, a); got != "1|link_remove|Forgejo" {
		t.Errorf("last audit row = %q, want the removed link", got)
	}
	if _, err := a.Session(t.Context(), logged.Token); !errors.Is(err, ErrNoSession) {
		t.Errorf("the session of the removed link: %v, want ErrNoSession", err)
	}
	if got := sessionCount(t, a, s.User.ID); got != "1" {
		t.Errorf("alice has %s sessions, want the one that removed the link", got)
	}
	// A login that was being checked during the removal starts no session.
	still := stillLinked(s.User, 1, oidc.Identity{Subject: "42"})
	if _, err := a.startSession(t.Context(), s.User, "provider", still); !errors.Is(err, ErrBadLogin) {
		t.Errorf("startSession after the removal: %v, want ErrBadLogin", err)
	}
	if err := a.Unlink(t.Context(), s, 1, password, ""); !errors.Is(err, ErrLinkNotFound) {
		t.Errorf("Unlink again: %v, want ErrLinkNotFound", err)
	}
	mustLink(t, a, fake, 1, s, password, "43")
	if _, err := a.startSession(t.Context(), s.User, "provider", still); !errors.Is(err, ErrBadLogin) {
		t.Errorf("startSession with another account linked since: %v, want ErrBadLogin", err)
	}
}

// TestNoPassword checks an account that a provider made: it has no password to
// confirm anything with until an admin gives it one, and keeps its link then,
// which until that moment was its only way in.
func TestNoPassword(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	makeAccounts(t, a, 1, true)
	logged, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{})
	if err != nil {
		t.Fatalf("AnswerFromProvider: %v", err)
	}
	s := logged.Session
	secret := auth.NewTOTPSecret().String()
	_, totpErr := a.EnableTOTP(t.Context(), s, "", secret, "")
	_, passkeyErr := a.BeginPasskey(t.Context(), s, passkeySite(t), "", "", "phone")
	_, linkErr := a.BeginLink(t.Context(), s, 1, "", "", providerCallback)
	for what, err := range map[string]error{
		"change the password": a.ChangePassword(t.Context(), s, "", "", "a new long password"),
		"turn on TOTP":        totpErr, "add a passkey": passkeyErr, "link": linkErr,
	} {
		if !errors.Is(err, ErrNoPassword) {
			t.Errorf("%s: %v, want ErrNoPassword", what, err)
		}
	}
	a.limiter.Succeeded("alice")
	if err := a.Unlink(t.Context(), s, 1, "", ""); !errors.Is(err, ErrNoPassword) {
		t.Errorf("unlink: %v, want ErrNoPassword", err)
	}
	if _, _, err := a.Login(t.Context(), "alice", "", "", "10.0.0.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("Login without a password: %v, want ErrBadLogin", err)
	}
	a.limiter.Succeeded("alice")

	for i, wantLinks := range []string{"1", "0"} {
		password, err := a.ResetPassword(t.Context(), CLI, s.User.ID)
		if err != nil {
			t.Fatalf("ResetPassword: %v", err)
		}
		if got := scalar(t, a.db, `SELECT count(*) FROM oidc_links`); got != wantLinks {
			t.Errorf("%s links after reset %d, want %s", got, i+1, wantLinks)
		}
		if _, got := mustLogin(t, a, "alice", password, ""); got.User.NoPassword {
			t.Error("the account still counts as one without a password")
		}
	}
}

func TestProviderLogin_Limited(t *testing.T) {
	a := newAccounts(t)
	fake := addProviders(t, a, "Forgejo")[0]
	s, password := passkeyUser(t, a, "alice")
	mustLink(t, a, fake, 1, s, password, "42")
	for a.limiter.Allow("alice", "10.0.0.9") {
		continue // locks alice
	}
	if _, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fake, 1), Session{}); err != nil {
		t.Errorf("provider login with the username locked: %v", err)
	}
	if a.limiter.Allow("alice", "10.0.0.8") {
		t.Error("a provider login unlocked the username")
	}
	for a.limiter.AllowIP("10.0.0.1") {
		continue
	}
	asked := fake.Requests()
	if _, err := a.BeginProviderLogin(t.Context(), 1, providerCallback, "10.0.0.1"); !errors.Is(err, ErrTooManyAttempts) {
		t.Errorf("one login too many: %v, want ErrTooManyAttempts", err)
	}
	if fake.Requests() != asked {
		t.Error("a login that was refused still asked the provider")
	}
}
