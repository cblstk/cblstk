package auth

import (
	"errors"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth/authtest"
)

const panelOrigin = "https://panel.example"

func mustPasskeyOrigin(t *testing.T, s string) PasskeyOrigin {
	t.Helper()
	o, ok := ParsePasskeyOrigin(s)
	if !ok {
		t.Fatalf("ParsePasskeyOrigin(%q) refused it", s)
	}
	return o
}

func TestParsePasskeyOrigin(t *testing.T) {
	tests := []struct {
		give     string
		wantHost string // "" if there can be no passkeys
	}{
		{give: "https://panel.example", wantHost: "panel.example"},
		{give: "https://panel.example:8443", wantHost: "panel.example"},
		{give: "http://localhost:8080", wantHost: "localhost"},
		{give: "http://localhost", wantHost: "localhost"},
		{give: "http://panel.example"},
		{give: "http://127.0.0.1:8080"},
		{give: "https://192.0.2.1"},
		{give: "https://[2001:db8::1]:8443"},
		{give: "https://"},
		{give: "panel.example"},
		{give: ""},
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			o, ok := ParsePasskeyOrigin(tt.give)
			if ok != (tt.wantHost != "") || o.Host() != tt.wantHost {
				t.Errorf("ParsePasskeyOrigin(%q) = host %q, %v; want host %q", tt.give, o.Host(), ok, tt.wantHost)
			}
		})
	}
}

// addPasskey adds device's passkey for user 7.
func addPasskey(t *testing.T, device *authtest.Authenticator) Passkey {
	t.Helper()
	key, err := tryAddPasskey(t, device)
	if err != nil {
		t.Fatalf("add a passkey: %v", err)
	}
	return key
}

func tryAddPasskey(t *testing.T, device *authtest.Authenticator) (Passkey, error) {
	t.Helper()
	request, err := mustPasskeyOrigin(t, panelOrigin).NewPasskey(7, "alice", nil)
	if err != nil {
		t.Fatalf("NewPasskey: %v", err)
	}
	return answerNew(t, request, device)
}

func answerNew(t *testing.T, request PasskeyRequest, device *authtest.Authenticator) (Passkey, error) {
	t.Helper()
	data, err := device.Create(request.Options)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := ParseNewPasskey(data)
	if err != nil {
		t.Fatalf("ParseNewPasskey: %v", err)
	}
	return request.CheckNew(answer)
}

func TestPasskey_AddAndLogIn(t *testing.T) {
	tests := []struct {
		name        string
		giveSynced  bool
		giveCounter uint32 // when added; 0 is a device that doesn't count
		giveNext    uint32 // at the login
	}{
		{name: "one that is synced, as phones make them", giveSynced: true},
		{name: "one that stays on its device and counts", giveCounter: 1, giveNext: 2},
		{name: "one that starts to count", giveCounter: 0, giveNext: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			device := authtest.New(panelOrigin)
			device.Synced, device.Counter = tt.giveSynced, tt.giveCounter
			key := addPasskey(t, device)
			if key.Synced != tt.giveSynced || key.Counter != tt.giveCounter {
				t.Errorf("added passkey: synced %v, counter %d; want %v, %d", key.Synced, key.Counter, tt.giveSynced, tt.giveCounter)
			}
			device.Counter = tt.giveNext
			counter, err := logInWith(t, device, 7, key)
			if err != nil || counter != tt.giveNext {
				t.Errorf("log in: counter %d, %v; want %d", counter, err, tt.giveNext)
			}
		})
	}
}

// logInWith logs in with device, for the panel knowing key as user owner's.
func logInWith(t *testing.T, device *authtest.Authenticator, owner int64, key Passkey) (uint32, error) {
	t.Helper()
	request, err := mustPasskeyOrigin(t, panelOrigin).PasskeyLogin()
	if err != nil {
		t.Fatalf("PasskeyLogin: %v", err)
	}
	return answerLogin(t, request, device, owner, key)
}

func answerLogin(t *testing.T, request PasskeyRequest, device *authtest.Authenticator, owner int64, key Passkey) (uint32, error) {
	t.Helper()
	data, err := device.Get(request.Options)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := ParsePasskeyLogin(data)
	if err != nil {
		t.Fatalf("ParsePasskeyLogin: %v", err)
	}
	if answer.Challenge() != request.Challenge() || string(answer.CredentialID()) != string(key.CredentialID) {
		t.Errorf("answer to challenge %q with passkey %x, want %q and %x",
			answer.Challenge(), answer.CredentialID(), request.Challenge(), key.CredentialID)
	}
	return request.CheckLogin(answer, owner, key)
}

func TestPasskeyRequest_CheckNew_Refuses(t *testing.T) {
	tests := []struct {
		name string
		lie  func(*authtest.Authenticator)
	}{
		{name: "another origin", lie: func(a *authtest.Authenticator) { a.Origin = "https://evil.example" }},
		{name: "another port", lie: func(a *authtest.Authenticator) { a.Origin = panelOrigin + ":8443" }},
		{name: "another host's passkey", lie: func(a *authtest.Authenticator) { a.RPID = "evil.example" }},
		{name: "no PIN or fingerprint", lie: func(a *authtest.Authenticator) { a.UserVerified = false }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			device := authtest.New(panelOrigin)
			tt.lie(device)
			if _, err := tryAddPasskey(t, device); !errors.Is(err, ErrBadPasskey) {
				t.Errorf("add: %v, want ErrBadPasskey", err)
			}
		})
	}
	t.Run("the answer to another challenge", func(t *testing.T) {
		site, device := mustPasskeyOrigin(t, panelOrigin), authtest.New(panelOrigin)
		first, err1 := site.NewPasskey(7, "alice", nil)
		second, err2 := site.NewPasskey(7, "alice", nil)
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
		first.Options = second.Options
		if _, err := answerNew(t, first, device); !errors.Is(err, ErrBadPasskey) {
			t.Errorf("add: %v, want ErrBadPasskey", err)
		}
	})
}

func TestPasskeyRequest_CheckLogin_Refuses(t *testing.T) {
	tests := []struct {
		name string
		lie  func(*authtest.Authenticator)
	}{
		{name: "another origin", lie: func(a *authtest.Authenticator) { a.Origin = "https://evil.example" }},
		{name: "another host's passkey", lie: func(a *authtest.Authenticator) { a.RPID = "evil.example" }},
		{name: "no PIN or fingerprint", lie: func(a *authtest.Authenticator) { a.UserVerified = false }},
		{name: "another key", lie: func(a *authtest.Authenticator) { a.NewKey() }},
		{name: "another user's", lie: func(a *authtest.Authenticator) { a.UserHandle = passkeyUser(8) }},
		{name: "no user", lie: func(a *authtest.Authenticator) { a.UserHandle = nil }},
		{name: "one that was not synced and now is", lie: func(a *authtest.Authenticator) { a.Synced = true }},
		{name: "a counter that stands still", lie: func(a *authtest.Authenticator) { a.Counter = 5 }},
		{name: "a counter that goes back", lie: func(a *authtest.Authenticator) { a.Counter = 4 }},
		{name: "a counter that is gone", lie: func(a *authtest.Authenticator) { a.Counter = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			device := authtest.New(panelOrigin)
			device.Counter = 5
			key := addPasskey(t, device)
			device.Counter = 6
			tt.lie(device)
			if counter, err := logInWith(t, device, 7, key); !errors.Is(err, ErrBadPasskey) || counter != 0 {
				t.Errorf("log in: counter %d, %v; want 0, ErrBadPasskey", counter, err)
			}
		})
	}
	t.Run("the answer to another challenge", func(t *testing.T) {
		device := authtest.New(panelOrigin)
		key := addPasskey(t, device)
		site := mustPasskeyOrigin(t, panelOrigin)
		first, err1 := site.PasskeyLogin()
		second, err2 := site.PasskeyLogin()
		data, err3 := device.Get(second.Options)
		answer, err4 := ParsePasskeyLogin(data)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		if _, err := first.CheckLogin(answer, 7, key); !errors.Is(err, ErrBadPasskey) {
			t.Errorf("log in: %v, want ErrBadPasskey", err)
		}
	})
}

func TestPasskeyOptions(t *testing.T) {
	site := mustPasskeyOrigin(t, panelOrigin)
	added, err := site.NewPasskey(7, "alice", [][]byte{[]byte("a passkey alice has")})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"id":"panel.example"`, `"name":"alice"`,
		`"userVerification":"required"`, `"residentKey":"required"`, `"attestation":"none"`,
		`"id":"YSBwYXNza2V5IGFsaWNlIGhhcw"`, // so that a device doesn't get a second one
	} {
		if !strings.Contains(added.Options, want) {
			t.Errorf("options to add a passkey: no %s in %s", want, added.Options)
		}
	}
	login, err := site.PasskeyLogin()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"rpId":"panel.example"`, `"userVerification":"required"`} {
		if !strings.Contains(login.Options, want) {
			t.Errorf("options to log in: no %s in %s", want, login.Options)
		}
	}
	if added.Challenge() == login.Challenge() || len(login.Challenge()) < 22 { // 16 bytes in base64
		t.Errorf("challenges %q and %q, want two long random ones", added.Challenge(), login.Challenge())
	}
}

func TestParsePasskeyAnswers_Refuse(t *testing.T) {
	for _, give := range []string{"", "null", "{}", "[]", `{"id":"YQ","rawId":"YQ","type":"public-key","response":{}}`} {
		if _, err := ParseNewPasskey([]byte(give)); !errors.Is(err, ErrBadPasskey) {
			t.Errorf("ParseNewPasskey(%q): %v, want ErrBadPasskey", give, err)
		}
		if _, err := ParsePasskeyLogin([]byte(give)); !errors.Is(err, ErrBadPasskey) {
			t.Errorf("ParsePasskeyLogin(%q): %v, want ErrBadPasskey", give, err)
		}
	}
}

// The zero PasskeyOrigin is a panel that can't have passkeys.
func TestPasskeyOrigin_Zero(t *testing.T) {
	if _, err := (PasskeyOrigin{}).NewPasskey(7, "alice", nil); err == nil {
		t.Error("NewPasskey without an origin works")
	}
	if _, err := (PasskeyOrigin{}).PasskeyLogin(); err == nil {
		t.Error("PasskeyLogin without an origin works")
	}
}
