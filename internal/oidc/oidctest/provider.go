// Package oidctest has an OpenID Connect provider in software, for tests: what
// a Forgejo does when someone logs in with it.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// Who may ask the provider for a login.
const (
	ClientID     = "cblstk-client"
	ClientSecret = "client-secret+/=" // with what a header needs escaped
)

// Provider is a provider over TLS, with one user. Its exported fields are what
// it tells the panel; a test changes them, before a request, to make it lie.
type Provider struct {
	*httptest.Server
	Subject  string // the user's id
	Username string
	// IDToken and UserInfo change what those say, if not nil.
	IDToken, UserInfo func(claims map[string]any)
	// Instead answers a path in place of the provider.
	Instead map[string]http.HandlerFunc

	mu        sync.Mutex
	requests  int
	codes     map[string]url.Values // the login each code is for
	key       *rsa.PrivateKey       // published
	signature *rsa.PrivateKey       // what ID tokens are signed with
}

// New returns an honest provider that runs until the test ends.
func New(t testing.TB) *Provider {
	t.Helper()
	p := &Provider{Subject: "42", Username: "alice", Instead: map[string]http.HandlerFunc{}, codes: map[string]url.Values{}}
	p.key = published()
	p.signature = p.key
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /keys", p.keys)
	mux.HandleFunc("GET /userinfo", p.userInfo)
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.requests++
		p.mu.Unlock()
		if instead := p.Instead[r.URL.Path]; instead != nil {
			instead(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}

// Transport reaches each of providers, whose certificates it trusts, and nobody
// else.
func Transport(providers ...*Provider) http.RoundTripper { return transport(providers) }

type transport []*Provider

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) {
	for _, p := range t {
		if "https://"+req.URL.Host == p.URL {
			return p.Client().Transport.RoundTrip(req)
		}
	}
	return nil, errors.New("no provider at " + req.URL.Host)
}

// Requests counts what the provider was asked so far.
func (p *Provider) Requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}

// NewKey signs ID tokens from now on with a key that the provider doesn't
// publish.
func (p *Provider) NewKey() { p.signature = newKey() }

// LogIn is the user's browser at address, where the panel has sent it: the
// user agrees, and the provider sends the browser back to the panel with what
// LogIn returns.
func (p *Provider) LogIn(address string) (url.Values, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	switch {
	case u.Scheme+"://"+u.Host+u.Path != p.URL+"/authorize":
		return nil, errors.New("not this provider: " + address)
	case q.Get("response_type") != "code" || q.Get("client_id") != ClientID || q.Get("redirect_uri") == "":
		return nil, errors.New("not a login: " + address)
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		return nil, errors.New("a login without PKCE: " + address)
	}
	code := rand.Text()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes[code] = q
	return url.Values{"code": {code}, "state": {q.Get("state")}}, nil
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	answer(w, http.StatusOK, map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/authorize",
		"token_endpoint":                        p.URL + "/token",
		"jwks_uri":                              p.URL + "/keys",
		"userinfo_endpoint":                     p.URL + "/userinfo",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

// token gives an ID token for a code: once, and only to the client that
// began the login.
func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	login, ok := p.codes[r.PostFormValue("code")]
	delete(p.codes, r.PostFormValue("code"))
	p.mu.Unlock()
	id, secret, _ := r.BasicAuth()
	id, _ = url.QueryUnescape(id)
	secret, _ = url.QueryUnescape(secret)
	challenge := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	switch {
	case id != ClientID || secret != ClientSecret:
		answer(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		return
	case !ok || login.Get("redirect_uri") != r.PostFormValue("redirect_uri") || login.Get("code_challenge") != encode(challenge[:]):
		answer(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		return
	}
	now := time.Now()
	claims := map[string]any{
		"iss": p.URL, "aud": ClientID, "sub": p.Subject, "nonce": login.Get("nonce"),
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	if p.IDToken != nil {
		p.IDToken(claims)
	}
	answer(w, http.StatusOK, map[string]any{
		"access_token": "access", "token_type": "bearer", "expires_in": 3600, "id_token": p.sign(claims),
	})
}

func (p *Provider) keys(w http.ResponseWriter, _ *http.Request) {
	answer(w, http.StatusOK, map[string]any{"keys": []any{map[string]any{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "key",
		"n": encode(p.key.N.Bytes()), "e": encode(binary.BigEndian.AppendUint32(nil, uint32(p.key.E))[1:]),
	}}})
}

func (p *Provider) userInfo(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer access" {
		answer(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
		return
	}
	claims := map[string]any{"sub": p.Subject, "preferred_username": p.Username, "name": "A Name"}
	if p.UserInfo != nil {
		p.UserInfo(claims)
	}
	answer(w, http.StatusOK, claims)
}

// sign returns claims as a signed token.
func (p *Provider) sign(claims map[string]any) string {
	header := map[string]any{"alg": "RS256", "kid": "key", "typ": "JWT"}
	text := encode(toJSON(header)) + "." + encode(toJSON(claims))
	sum := sha256.Sum256([]byte(text))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.signature, crypto.SHA256, sum[:])
	if err != nil {
		panic(err) // only a broken Go could
	}
	return text + "." + encode(signature)
}

// published is every provider's key: making one takes a while.
var published = sync.OnceValue(newKey)

func newKey() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err) // only a broken Go could
	}
	return key
}

func answer(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(toJSON(body))
}

func toJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // a test's claims are always JSON
	}
	return data
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
