package oidc

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc/oidctest"
)

const callback = "https://panel.example/login/with/1/callback"

const discoveryPath = "/.well-known/openid-configuration"

// newProvider returns a fake provider, how the panel knows it, and a client
// that reaches it.
func newProvider(t *testing.T) (*oidctest.Provider, Provider, Client) {
	t.Helper()
	fake := oidctest.New(t)
	p := Provider{Issuer: fake.URL, ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret}
	return fake, p, Client{Transport: oidctest.Transport(fake)}
}

// logIn begins a login and has the user agree to it at fake.
func logIn(t *testing.T, fake *oidctest.Provider, p Provider, c Client) (Login, url.Values) {
	t.Helper()
	login, err := c.Begin(t.Context(), p, callback)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	back, err := fake.LogIn(login.URL)
	if err != nil {
		t.Fatalf("at the provider: %v", err)
	}
	return login, back
}

func TestLogin(t *testing.T) {
	fake, p, c := newProvider(t)
	login, back := logIn(t, fake, p, c)
	if got := back.Get("state"); got == "" || got != login.State {
		t.Errorf("the provider was given state %q, the login has %q", got, login.State)
	}
	got, err := c.Finish(t.Context(), p, login, back.Get("code"))
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if want := (Identity{Subject: "42", Username: "alice"}); got != want {
		t.Errorf("Finish = %+v, want %+v", got, want)
	}
}

func TestLoginsDiffer(t *testing.T) {
	_, p, c := newProvider(t)
	seen := map[string]bool{}
	for range 3 {
		login, err := c.Begin(t.Context(), p, callback)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		u, err := url.Parse(login.URL)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"state", "nonce", "code_challenge"} {
			value := u.Query().Get(name)
			if len(value) < 22 || seen[value] { // 22 characters of base64 are 128 bits
				t.Errorf("%s = %q, want a new random text", name, value)
			}
			seen[value] = true
		}
	}
}

func TestFinishRefuses(t *testing.T) {
	set := func(name string, value any) func(map[string]any) {
		return func(claims map[string]any) { claims[name] = value }
	}
	tests := []struct {
		name string
		lie  func(*oidctest.Provider)
	}{
		{"another nonce", func(f *oidctest.Provider) { f.IDToken = set("nonce", "other") }},
		{"no nonce", func(f *oidctest.Provider) { f.IDToken = func(c map[string]any) { delete(c, "nonce") } }},
		{"another issuer", func(f *oidctest.Provider) { f.IDToken = set("iss", "https://other.example") }},
		{"another audience", func(f *oidctest.Provider) { f.IDToken = set("aud", "other") }},
		{"expired", func(f *oidctest.Provider) { f.IDToken = set("exp", time.Now().Add(-time.Minute).Unix()) }},
		{"another key", func(f *oidctest.Provider) { f.NewKey() }},
		{"no subject", func(f *oidctest.Provider) { f.Subject = "" }},
		{"a huge subject", func(f *oidctest.Provider) { f.Subject = strings.Repeat("x", 256) }},
		{"someone else's UserInfo", func(f *oidctest.Provider) { f.UserInfo = set("sub", "43") }},
		{"no ID token", func(f *oidctest.Provider) {
			f.Instead["/token"] = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"access_token": "access", "token_type": "bearer"}`)
			}
		}},
		{"no UserInfo", func(f *oidctest.Provider) { f.Instead["/userinfo"] = http.NotFound }},
		{"no keys", func(f *oidctest.Provider) { f.Instead["/keys"] = http.NotFound }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, p, c := newProvider(t)
			tt.lie(fake)
			login, back := logIn(t, fake, p, c)
			got, err := c.Finish(t.Context(), p, login, back.Get("code"))
			if !errors.Is(err, ErrRefused) || got != (Identity{}) {
				t.Errorf("Finish = %+v, %v, want ErrRefused", got, err)
			}
		})
	}
}

func TestFinishNeedsItsOwnLogin(t *testing.T) {
	fake, p, c := newProvider(t)
	_, others := logIn(t, fake, p, c)
	second, _ := logIn(t, fake, p, c)
	if _, err := c.Finish(t.Context(), p, second, others.Get("code")); !errors.Is(err, ErrRefused) {
		t.Errorf("with another login's code: %v, want ErrRefused", err)
	}

	first, back := logIn(t, fake, p, c)
	if _, err := c.Finish(t.Context(), p, first, back.Get("code")); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if _, err := c.Finish(t.Context(), p, first, back.Get("code")); !errors.Is(err, ErrRefused) {
		t.Errorf("a second time: %v, want ErrRefused", err)
	}

	login, back := logIn(t, fake, p, c)
	p.ClientSecret = "wrong"
	if _, err := c.Finish(t.Context(), p, login, back.Get("code")); !errors.Is(err, ErrRefused) {
		t.Errorf("with a wrong secret: %v, want ErrRefused", err)
	}
}

func TestFinishWithoutCode(t *testing.T) {
	fake, p, c := newProvider(t)
	login, _ := logIn(t, fake, p, c)
	before := fake.Requests()
	if _, err := c.Finish(t.Context(), p, login, ""); !errors.Is(err, ErrRefused) {
		t.Errorf("Finish = %v, want ErrRefused", err)
	}
	if after := fake.Requests(); after != before {
		t.Errorf("it asked the provider %d times for nothing", after-before)
	}
}

func TestSecretsStayWithTheProvider(t *testing.T) {
	elsewhere := oidctest.New(t)
	fake, p, _ := newProvider(t)
	c := Client{Transport: oidctest.Transport(fake, elsewhere)}
	login, back := logIn(t, fake, p, c)
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		fake.Instead["/token"] = http.RedirectHandler(elsewhere.URL+"/token", status).ServeHTTP
		if _, err := c.Finish(t.Context(), p, login, back.Get("code")); !errors.Is(err, ErrRefused) {
			t.Errorf("a token address that redirects with %d: %v, want ErrRefused", status, err)
		}
	}
	if n := elsewhere.Requests(); n != 0 {
		t.Errorf("the redirect was followed %d times, with the client's secret", n)
	}
	for _, text := range []string{fmt.Sprint(p), fmt.Sprintf("%+v", p)} {
		if strings.Contains(text, oidctest.ClientSecret) {
			t.Errorf("the provider prints as %q, with its secret", text)
		}
	}
}

func TestUnavailable(t *testing.T) {
	tests := []struct {
		name   string
		answer http.HandlerFunc
	}{
		{"not there", http.NotFound},
		{"a long failure", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, strings.Repeat("x", 10_000), http.StatusInternalServerError)
		}},
		{"no JSON", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") }},
		{"redirects without end", http.RedirectHandler(discoveryPath, http.StatusFound).ServeHTTP},
		{"another issuer", documentWith("issuer", "https://other.example")},
		{"a huge answer", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"padding": "%s",`, strings.Repeat("x", maxBytes))
			documentWith("issuer", "https://"+r.Host)(skipBrace{w}, r)
		}},
		{"a login page over http", documentWith("authorization_endpoint", "http://other.example/authorize")},
		{"a login page that is a script", documentWith("authorization_endpoint", "javascript:alert(1)")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, p, c := newProvider(t)
			fake.Instead[discoveryPath] = tt.answer
			login, err := c.Begin(t.Context(), p, callback)
			if !errors.Is(err, ErrUnavailable) || login != (Login{}) {
				t.Errorf("Begin = %+v, %v, want ErrUnavailable", login, err)
			}
			if err != nil && len(err.Error()) > 1000 {
				t.Errorf("the error has %d bytes of the answer", len(err.Error()))
			}
			if n := fake.Requests(); n > 10 {
				t.Errorf("it asked %d times", n)
			}
		})
	}
}

// skipBrace writes a JSON object without its opening brace.
type skipBrace struct{ http.ResponseWriter }

func (w skipBrace) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b[1:])
	return n + 1, err
}

// documentWith answers with an honest discovery document but for one field.
func documentWith(name, value string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		doc := map[string]string{
			"issuer": "https://" + r.Host, "authorization_endpoint": "https://" + r.Host + "/authorize",
			"token_endpoint": "https://" + r.Host + "/token", "jwks_uri": "https://" + r.Host + "/keys",
			"userinfo_endpoint": "https://" + r.Host + "/userinfo",
		}
		doc[name] = value
		var fields []string
		for k, v := range doc {
			fields = append(fields, fmt.Sprintf("%q: %q", k, v))
		}
		_, _ = fmt.Fprintf(w, "{%s}", strings.Join(fields, ", "))
	}
}

func TestNeverWithoutTLS(t *testing.T) {
	fake, p, c := newProvider(t)
	asked := 0
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		documentWith("issuer", fake.URL)(w, r)
	}))
	defer plain.Close()

	fake.Instead[discoveryPath] = http.RedirectHandler(plain.URL, http.StatusFound).ServeHTTP
	if _, err := c.Begin(t.Context(), p, callback); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a redirect to http: %v, want ErrUnavailable", err)
	}
	fake.Instead[discoveryPath] = documentWith("token_endpoint", plain.URL)
	login, back := logIn(t, fake, p, c)
	if _, err := c.Finish(t.Context(), p, login, back.Get("code")); !errors.Is(err, ErrRefused) {
		t.Errorf("a token address with http: %v, want ErrRefused", err)
	}
	if asked != 0 {
		t.Errorf("%d requests went out without TLS", asked)
	}
}

// silent never answers.
type silent struct{}

func (silent) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestSlowProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		c := Client{Transport: silent{}}
		if _, err := c.Begin(t.Context(), Provider{Issuer: "https://slow.example"}, callback); !errors.Is(err, ErrUnavailable) {
			t.Errorf("Begin = %v, want ErrUnavailable", err)
		}
		if waited := time.Since(start); waited > 30*time.Second {
			t.Errorf("it waited %v", waited)
		}
	})
}

// slow takes ten seconds for each answer of the provider.
type slow struct{ *oidctest.Provider }

func (s slow) RoundTrip(req *http.Request) (*http.Response, error) {
	select {
	case <-time.After(10 * time.Second):
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	w := httptest.NewRecorder()
	s.Config.Handler.ServeHTTP(w, req)
	return w.Result(), nil
}

func TestSlowAnswersAddUp(t *testing.T) {
	fake, p, _ := newProvider(t)
	synctest.Test(t, func(t *testing.T) {
		c := Client{Transport: slow{fake}}
		login, back := logIn(t, fake, p, c)
		start := time.Now()
		if _, err := c.Finish(t.Context(), p, login, back.Get("code")); !errors.Is(err, ErrRefused) {
			t.Errorf("Finish = %v, want ErrRefused", err)
		}
		if waited := time.Since(start); waited > 30*time.Second {
			t.Errorf("it waited %v", waited)
		}
	})
}

// noKeys answers as the provider does, but never with its keys.
type noKeys struct{ *oidctest.Provider }

func (n noKeys) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/keys" {
		return silent{}.RoundTrip(req)
	}
	w := httptest.NewRecorder()
	n.Config.Handler.ServeHTTP(w, req)
	return w.Result(), nil
}

// The library fetches keys in a goroutine of its own, which must end too: the
// bubble fails the test if it doesn't.
func TestKeysNeverCome(t *testing.T) {
	fake, p, _ := newProvider(t)
	synctest.Test(t, func(t *testing.T) {
		c := Client{Transport: noKeys{fake}}
		login, back := logIn(t, fake, p, c)
		if _, err := c.Finish(t.Context(), p, login, back.Get("code")); !errors.Is(err, ErrRefused) {
			t.Errorf("Finish = %v, want ErrRefused", err)
		}
	})
}

func TestDiscover(t *testing.T) {
	fake, _, c := newProvider(t)
	upper := strings.Replace(fake.URL, "https", "HTTPS", 1)
	for _, address := range []string{fake.URL, fake.URL + "/", " " + fake.URL + " ", upper} {
		got, err := c.Discover(t.Context(), address)
		if err != nil || got != fake.URL {
			t.Errorf("Discover(%q) = %q, %v, want %q", address, got, err, fake.URL)
		}
	}

	// Its ID tokens have the issuer as the document writes it.
	fake.Instead[discoveryPath] = documentWith("issuer", fake.URL+"/")
	if got, err := c.Discover(t.Context(), fake.URL); err != nil || got != fake.URL+"/" {
		t.Errorf("an issuer with a slash = %q, %v, want %q", got, err, fake.URL+"/")
	}

	fake.Instead[discoveryPath] = documentWith("issuer", "https://other.example")
	if got, err := c.Discover(t.Context(), fake.URL); !errors.Is(err, ErrUnavailable) || got != "" {
		t.Errorf("another issuer = %q, %v, want ErrUnavailable", got, err)
	}
}

func TestDiscoverRefusesAddress(t *testing.T) {
	c := Client{Transport: silent{}}
	for _, address := range []string{
		"", "git.example", "http://git.example", "https://", "https://:443", "ftp://git.example", "https://user@git.example",
		"https://user:pass@git.example", "https://git.example?a=b", "https://git.example/?", "https://git.example#a", "https://git.\nexample",
		"https://git.example/" + strings.Repeat("x", 300),
	} {
		t.Run(address, func(t *testing.T) {
			if _, err := c.Discover(t.Context(), address); !errors.Is(err, ErrAddress) {
				t.Errorf("Discover = %v, want ErrAddress", err)
			}
		})
	}
}
