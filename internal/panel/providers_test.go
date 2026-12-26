package panel

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc/oidctest"
)

// providerSettings are right for every fake provider.
func providerSettings(name string) ProviderSettings {
	return ProviderSettings{Name: name, ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret}
}

// addProviders adds a fake provider for each name, with the ids 1, 2 and so on.
func addProviders(t *testing.T, a *Accounts, names ...string) []*oidctest.Provider {
	t.Helper()
	var fakes []*oidctest.Provider
	for range names {
		fakes = append(fakes, oidctest.New(t))
	}
	a.oidc = oidc.Client{Transport: oidctest.Transport(fakes...)}
	for i, name := range names {
		id, err := a.AddLoginProvider(t.Context(), CLI, fakes[i].URL, providerSettings(name))
		if err != nil || id != int64(i+1) {
			t.Fatalf("AddLoginProvider(%s) = %d, %v", name, id, err)
		}
	}
	return fakes
}

// makeAccounts has provider id make accounts, or not.
func makeAccounts(t *testing.T, a *Accounts, id int64, makes bool) {
	t.Helper()
	if _, err := a.db.ExecContext(t.Context(), `UPDATE oidc_providers SET make_accounts = ? WHERE id = ?`, makes, id); err != nil {
		t.Fatal(err)
	}
}

func providerRow(t *testing.T, a *Accounts, id int64) string {
	t.Helper()
	return scalar(t, a.db, `SELECT name || '|' || client_id || '|' || client_secret || '|' || make_accounts FROM oidc_providers WHERE id = ?`, id)
}

func TestLoginProviders(t *testing.T) {
	a := newAccounts(t)
	root, _ := mustCreate(t, a, "root", true)
	admin := sessionOf(t, a, root)
	by := admin.Actor()
	fakes := addProviders(t, a, "Forgejo", "Codeberg")

	list, err := a.LoginProviders(t.Context(), by)
	want := []LoginProvider{
		{ID: 2, Name: "Codeberg", Issuer: fakes[1].URL, ClientID: oidctest.ClientID},
		{ID: 1, Name: "Forgejo", Issuer: fakes[0].URL, ClientID: oidctest.ClientID},
	}
	if err != nil || fmt.Sprint(list) != fmt.Sprint(want) {
		t.Errorf("LoginProviders = %+v, %v; want %+v", list, err, want)
	}

	// Without a new secret the old one stays.
	st := ProviderSettings{Name: " My Forgejo ", ClientID: " new-id ", MakesAccounts: true}
	if err := a.SetLoginProvider(t.Context(), by, 1, st); err != nil {
		t.Fatalf("SetLoginProvider: %v", err)
	}
	if got, want := providerRow(t, a, 1), "My Forgejo|new-id|"+oidctest.ClientSecret+"|1"; got != want {
		t.Errorf("provider 1 = %q, want %q", got, want)
	}
	if got := lastAudit(t, a); got != "1|provider_change|My Forgejo, makes accounts" {
		t.Errorf("last audit row = %q, want the change", got)
	}
	st.ClientSecret, st.MakesAccounts = " new-secret ", false
	if err := a.SetLoginProvider(t.Context(), by, 1, st); err != nil {
		t.Fatalf("SetLoginProvider: %v", err)
	}
	if got, want := providerRow(t, a, 1), "My Forgejo|new-id|new-secret|0"; got != want {
		t.Errorf("provider 1 = %q, want %q", got, want)
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM audit_log WHERE detail LIKE '%secret%'`); got != "0" {
		t.Errorf("%s audit rows hold a client secret", got)
	}

	if err := a.RemoveLoginProvider(t.Context(), admin, 1); err != nil {
		t.Fatalf("RemoveLoginProvider: %v", err)
	}
	if got := lastAudit(t, a); got != "1|provider_remove|My Forgejo" {
		t.Errorf("last audit row = %q, want the removal", got)
	}
	if buttons, err := a.ProviderButtons(t.Context()); err != nil || fmt.Sprint(buttons) != "[{2 Codeberg}]" {
		t.Errorf("ProviderButtons = %v, %v; want Codeberg's alone", buttons, err)
	}
	for what, err := range map[string]error{
		"change": a.SetLoginProvider(t.Context(), by, 1, st),
		"remove": a.RemoveLoginProvider(t.Context(), admin, 1),
	} {
		if !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("%s a provider that is gone: %v, want ErrProviderNotFound", what, err)
		}
	}
}

// TestNextLoginProvider checks the id that the callback address to register at a
// new provider needs, before there is one.
func TestNextLoginProvider(t *testing.T) {
	a := newAccounts(t)
	root, _ := mustCreate(t, a, "root", true)
	next := func(want int64) {
		t.Helper()
		if id, err := a.NextLoginProvider(t.Context(), CLI); err != nil || id != want {
			t.Errorf("NextLoginProvider = %d, %v; want %d", id, err, want)
		}
	}
	next(1)
	addProviders(t, a, "Forgejo", "Codeberg")
	next(3)
	if err := a.RemoveLoginProvider(t.Context(), sessionOf(t, a, root), 2); err != nil {
		t.Fatal(err)
	}
	next(3) // an id is never used again
}

func TestLoginProviders_AdminsOnly(t *testing.T) {
	a := newAccounts(t)
	fakes := addProviders(t, a, "Forgejo")
	asked := fakes[0].Requests()
	bob, _ := passkeyUser(t, a, "bob")
	by := bob.Actor()
	_, listErr := a.LoginProviders(t.Context(), by)
	_, nextErr := a.NextLoginProvider(t.Context(), by)
	_, addErr := a.AddLoginProvider(t.Context(), by, fakes[0].URL, providerSettings("x"))
	for what, err := range map[string]error{
		"list": listErr, "next": nextErr, "add": addErr,
		"change": a.SetLoginProvider(t.Context(), by, 1, providerSettings("x")),
		"remove": a.RemoveLoginProvider(t.Context(), bob, 1),
	} {
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: %v, want ErrForbidden", what, err)
		}
	}
	if got := fakes[0].Requests(); got != asked {
		t.Error("the panel asked a provider for someone who may not add one")
	}
	if got := scalar(t, a.db, `SELECT group_concat(name) FROM oidc_providers`); got != "Forgejo" {
		t.Errorf("providers = %q, want Forgejo untouched", got)
	}
}

func TestAddLoginProvider_Refuses(t *testing.T) {
	a := newAccounts(t)
	fakes := addProviders(t, a, "Forgejo", "Other")
	root, _ := mustCreate(t, a, "root", true)
	if err := a.RemoveLoginProvider(t.Context(), sessionOf(t, a, root), 2); err != nil {
		t.Fatal(err)
	}
	free := fakes[1].URL
	with := func(change func(*ProviderSettings)) ProviderSettings {
		st := providerSettings("New")
		change(&st)
		return st
	}
	tests := []struct {
		name    string
		address string
		give    ProviderSettings
		want    error
	}{
		{"no name", free, with(func(st *ProviderSettings) { st.Name = " " }), ErrInvalidProvider},
		{"no client ID", free, with(func(st *ProviderSettings) { st.ClientID = "" }), ErrInvalidProvider},
		{"client ID with a line break", free, with(func(st *ProviderSettings) { st.ClientID = "a\nb" }), ErrInvalidProvider},
		{"no secret", free, with(func(st *ProviderSettings) { st.ClientSecret = " " }), ErrInvalidProvider},
		{"secret not ASCII", free, with(func(st *ProviderSettings) { st.ClientSecret = "é" }), ErrInvalidProvider},
		{"huge secret", free, with(func(st *ProviderSettings) { st.ClientSecret = strings.Repeat("x", 513) }), ErrInvalidProvider},
		{"name taken, in another case", free, providerSettings("forgejo"), ErrProviderTaken},
		{"address taken", fakes[0].URL + "/", providerSettings("New"), ErrProviderTaken},
		{"no https", "http://git.example", providerSettings("New"), oidc.ErrAddress},
		{"nobody there", "https://git.example", providerSettings("New"), oidc.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if id, err := a.AddLoginProvider(t.Context(), CLI, tt.address, tt.give); !errors.Is(err, tt.want) || id != 0 {
				t.Errorf("AddLoginProvider = %d, %v; want %v", id, err, tt.want)
			}
		})
	}
	if got := scalar(t, a.db, `SELECT count(*) FROM oidc_providers`); got != "1" {
		t.Errorf("%s providers, want the first alone", got)
	}

	_, err := a.AddLoginProvider(t.Context(), CLI, free, ProviderSettings{ClientSecret: "é"})
	if problems, ok := errors.AsType[*ProblemsError](err); !ok || len(problems.Problems) != 3 {
		t.Errorf("AddLoginProvider with nothing right: %v, want its three problems at once", err)
	}
	if id, err := a.AddLoginProvider(t.Context(), CLI, free, providerSettings("New")); err != nil || id != 3 {
		t.Errorf("AddLoginProvider = %d, %v; want id 3: that of a removed one is not used again", id, err)
	}
	if err := a.SetLoginProvider(t.Context(), CLI, 3, providerSettings("FORGEJO")); !errors.Is(err, ErrProviderTaken) {
		t.Errorf("SetLoginProvider to a name that is taken: %v, want ErrProviderTaken", err)
	}
	if err := a.SetLoginProvider(t.Context(), CLI, 3, ProviderSettings{Name: "New"}); !errors.Is(err, ErrInvalidProvider) {
		t.Errorf("SetLoginProvider without a client ID: %v, want ErrInvalidProvider", err)
	}
}

// TestRemoveLoginProvider_EndsSessions checks that nobody stays in by a
// provider that is gone, not even the admin who removes it, but for the session
// they do it in.
func TestRemoveLoginProvider_EndsSessions(t *testing.T) {
	a := newAccounts(t)
	fakes := addProviders(t, a, "Forgejo", "Codeberg")
	root, rootPassword := mustCreate(t, a, "root", true)
	admin := sessionOf(t, a, root)
	alice, password := passkeyUser(t, a, "alice")
	bob, bobs := passkeyUser(t, a, "bob")
	mustLink(t, a, fakes[0], 1, admin, rootPassword, "1")
	mustLink(t, a, fakes[0], 1, alice, password, "2")
	mustLink(t, a, fakes[1], 2, bob, bobs, "1")
	fakes[0].Subject = "1"
	byProvider, err := a.AnswerFromProvider(t.Context(), fromLogin(t, a, fakes[0], 1), Session{})
	if err != nil || byProvider.Session.User.ID != root.ID {
		t.Fatalf("root's login with the provider = %+v, %v", byProvider.Session.User, err)
	}
	if err := a.RemoveLoginProvider(t.Context(), admin, 1); err != nil {
		t.Fatalf("RemoveLoginProvider: %v", err)
	}
	if _, err := a.Session(t.Context(), byProvider.Token); !errors.Is(err, ErrNoSession) {
		t.Errorf("the admin's session by the removed provider: %v, want ErrNoSession", err)
	}
	for _, tt := range []struct {
		who  Session
		want string
	}{{admin, "1"}, {alice, "0"}, {bob, "1"}} {
		if got := sessionCount(t, a, tt.who.User.ID); got != tt.want {
			t.Errorf("%s has %s sessions, want %s", tt.who.User.Username, got, tt.want)
		}
	}
	if got := scalar(t, a.db, `SELECT group_concat(user_id || ' at ' || provider_id) FROM oidc_links`); got != fmt.Sprintf("%d at 2", bob.User.ID) {
		t.Errorf("links left = %q, want bob's at Codeberg", got)
	}
}
