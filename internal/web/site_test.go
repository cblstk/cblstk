package web

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestParsePublicURL(t *testing.T) {
	for give, want := range map[string]string{
		"https://panel.example":         "https://panel.example",
		"https://Panel.Example/":        "https://panel.example",
		"HTTPS://panel.example":         "https://panel.example",
		"https://panel.example:8443":    "https://panel.example:8443",
		"https://panel.example:443":     "https://panel.example",
		"https://[2001:db8::1]":         "https://[2001:db8::1]",
		"https://[2001:db8::1]:8443/":   "https://[2001:db8::1]:8443",
		"https://panel.example:65535":   "https://panel.example:65535",
		"https://panel.example:1":       "https://panel.example:1",
		"https://sub.panel.example":     "https://sub.panel.example",
		"https://192.0.2.10":            "https://192.0.2.10",
		"https://panel.example.:8443":   "https://panel.example.:8443",
		"https://xn--pnel-loa.example/": "https://xn--pnel-loa.example",
	} {
		u, err := ParsePublicURL(give)
		if err != nil || u.String() != want || u.IsZero() {
			t.Errorf("ParsePublicURL(%q) = %q, %v; want %q", give, u, err, want)
		}
	}
	if u, err := ParsePublicURL(""); err != nil || !u.IsZero() || u.String() != "" {
		t.Errorf(`ParsePublicURL("") = %q, %v; want the zero PublicURL`, u, err)
	}
	for _, give := range []string{
		"http://panel.example",            // TLS is the point
		"panel.example",                   // no scheme
		"//panel.example",                 // no scheme
		"ftp://panel.example",             // another scheme
		"https://",                        // no host
		"https://:8443",                   // no host name
		"https://panel.example/cblstk",    // a path: the panel serves from /
		"https://panel.example/?",         // an empty query
		"https://panel.example?x=1",       // a query
		"https://panel.example#top",       // a fragment
		"https://user:pw@panel.example",   // userinfo
		"https://panel.example:0",         // port out of range
		"https://panel.example:65536",     // port out of range
		"https://panel.example:https",     // a named port
		"https:panel.example",             // opaque
		"https://panel example",           // a space
		" https://panel.example",          // leading space
		"https://panel.example/%2e%2e",    // an escaped path
		"https://pan\x7fel.example",       // a control character
		"https://panel.example:8443:8443", // two ports
	} {
		if u, err := ParsePublicURL(give); err == nil {
			t.Errorf("ParsePublicURL(%q) = %q, want an error", give, u)
		}
	}
}

func mustPublicURL(t *testing.T, s string) PublicURL {
	t.Helper()
	u, err := ParsePublicURL(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestGuardPublicHost(t *testing.T) {
	h := guard(okHandler, Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example")})
	for host, want := range map[string]int{
		"panel.example":      http.StatusOK,
		"Panel.EXAMPLE":      http.StatusOK,
		"localhost:8080":     http.StatusOK, // an SSH tunnel, or curl on the machine
		"127.0.0.1:8080":     http.StatusOK,
		"panel.example:8080": http.StatusForbidden,
		"panel.example:443":  http.StatusForbidden, // browsers leave the default port out
		"panel.example.":     http.StatusForbidden,
		"evil.example":       http.StatusForbidden,
		"sub.panel.example":  http.StatusForbidden,
		"localhost":          http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, rec.Code, want)
		}
	}
	for origin, want := range map[string]int{
		"https://panel.example": http.StatusOK,
		"https://evil.example":  http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		req.Host = "panel.example"
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("POST from %q: status %d, want %d", origin, rec.Code, want)
		}
	}
}

func TestGuardWithoutPublicURL(t *testing.T) {
	h := guard(okHandler, Site{Port: "443"})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "panel.example"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a non-loopback Host with no public URL: status %d, want 403", rec.Code)
	}
}

// behindProxy is handlerWith for a panel behind a reverse proxy at
// https://panel.example.
func behindProxy(t *testing.T, a Accounts) func(*http.Request) *httptest.ResponseRecorder {
	h := NewHandler(Site{Port: "8080", Public: mustPublicURL(t, "https://panel.example")}, demoPanel(), a, slog.New(slog.DiscardHandler))
	return func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
}

// proxiedLogin is alice's login as the proxy passes it on: from
// remoteAddr, with the X-Forwarded-For headers xff.
func proxiedLogin(remoteAddr string, xff ...string) *http.Request {
	form := url.Values{"username": {"alice"}, "password": {"right password"}}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Host = "panel.example"
	req.RemoteAddr = remoteAddr
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://panel.example")
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	return req
}

func TestSessionCookie_BehindProxy(t *testing.T) {
	rec := behindProxy(t, &fakeAccounts{})(proxiedLogin("127.0.0.1:40000", "203.0.113.9"))
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) != 1 || !cookies[0].Secure {
		t.Errorf("login behind the proxy: %d, cookies %v; want 303 and one Secure cookie", rec.Code, cookies)
	}
}

// TestLoginClientIP checks the address the login limiter counts: the
// proxy's X-Forwarded-For entry only behind the proxy and only from
// loopback, where the proxy is.
func TestLoginClientIP(t *testing.T) {
	tests := []struct {
		name       string
		giveProxy  bool
		giveRemote string
		giveXFF    []string
		want       string
	}{
		{name: "proxied", giveProxy: true, giveRemote: "127.0.0.1:40000", giveXFF: []string{"203.0.113.9"}, want: "203.0.113.9"},
		{name: "proxied over IPv6 loopback", giveProxy: true, giveRemote: "[::1]:40000", giveXFF: []string{"2001:db8::5"}, want: "2001:db8::5"},
		{name: "client's own entry before the proxy's", giveProxy: true, giveRemote: "127.0.0.1:40000",
			giveXFF: []string{"198.51.100.1, 203.0.113.9"}, want: "203.0.113.9"},
		{name: "two header lines", giveProxy: true, giveRemote: "127.0.0.1:40000",
			giveXFF: []string{"198.51.100.1", "203.0.113.9"}, want: "203.0.113.9"},
		{name: "spaces", giveProxy: true, giveRemote: "127.0.0.1:40000", giveXFF: []string{"198.51.100.1 ,  203.0.113.9 "}, want: "203.0.113.9"},
		{name: "not an address", giveProxy: true, giveRemote: "127.0.0.1:40000", giveXFF: []string{"203.0.113.9, nope"}, want: "127.0.0.1"},
		{name: "empty last entry", giveProxy: true, giveRemote: "127.0.0.1:40000", giveXFF: []string{"203.0.113.9,"}, want: "127.0.0.1"},
		{name: "with a port", giveProxy: true, giveRemote: "127.0.0.1:40000", giveXFF: []string{"203.0.113.9:5000"}, want: "127.0.0.1"},
		{name: "no header from loopback", giveProxy: true, giveRemote: "127.0.0.1:40000", want: "127.0.0.1"},
		{name: "not from the proxy", giveProxy: true, giveRemote: "192.0.2.7:51000", giveXFF: []string{"203.0.113.9"}, want: "192.0.2.7"},
		{name: "no proxy", giveRemote: "127.0.0.1:40000", giveXFF: []string{"203.0.113.9"}, want: "127.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{}
			req := proxiedLogin(tt.giveRemote, tt.giveXFF...)
			site := Site{Port: "8080"}
			if tt.giveProxy {
				site.Public = mustPublicURL(t, "https://panel.example")
			} else {
				req.Host = "localhost:8080"
				req.Header.Del("Origin")
			}
			rec := httptest.NewRecorder()
			NewHandler(site, demoPanel(), a, slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
			if rec.Code != http.StatusSeeOther || len(a.logins) != 1 {
				t.Fatalf("login: %d with %d attempts, want 303 and one", rec.Code, len(a.logins))
			}
			if want := "alice||" + tt.want; a.logins[0] != want {
				t.Errorf("login attempt = %q, want %q", a.logins[0], want)
			}
		})
	}
}

// onSocket is the Site of a panel on a Unix socket behind the proxy at
// https://panel.example.
func onSocket(t *testing.T) Site {
	return Site{Socket: true, Public: mustPublicURL(t, "https://panel.example")}
}

func TestGuardHostOnSocket(t *testing.T) {
	// Only the proxy reaches the socket, and it passes the browser's Host:
	// the public one. No loopback Host names the panel there.
	h := guard(okHandler, onSocket(t))
	for host, want := range map[string]int{
		"panel.example":  http.StatusOK,
		"PANEL.example":  http.StatusOK,
		"localhost":      http.StatusForbidden,
		"localhost:80":   http.StatusForbidden,
		"127.0.0.1":      http.StatusForbidden,
		"[::1]:8080":     http.StatusForbidden,
		"evil.example":   http.StatusForbidden,
		"":               http.StatusForbidden,
		"panel.example:": http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q on the socket: status %d, want %d", host, rec.Code, want)
		}
	}
}

// TestLoginClientIPOnSocket checks the address the login limiter counts on
// the Unix socket, which only the proxy can open: the proxy's
// X-Forwarded-For entry, whatever the socket's peer address.
func TestLoginClientIPOnSocket(t *testing.T) {
	tests := []struct {
		name       string
		giveRemote string
		giveXFF    []string
		want       string
	}{
		{name: "proxied", giveRemote: "@", giveXFF: []string{"203.0.113.9"}, want: "203.0.113.9"},
		{name: "no peer address", giveRemote: "", giveXFF: []string{"2001:db8::5"}, want: "2001:db8::5"},
		{name: "client's own entry before the proxy's", giveRemote: "@", giveXFF: []string{"198.51.100.1, 203.0.113.9"}, want: "203.0.113.9"},
		{name: "two header lines", giveRemote: "@", giveXFF: []string{"198.51.100.1", "203.0.113.9"}, want: "203.0.113.9"},
		{name: "not an address", giveRemote: "@", giveXFF: []string{"203.0.113.9, nope"}, want: "unix"},
		{name: "no header", giveRemote: "@", want: "unix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{}
			rec := httptest.NewRecorder()
			NewHandler(onSocket(t), demoPanel(), a, slog.New(slog.DiscardHandler)).ServeHTTP(rec, proxiedLogin(tt.giveRemote, tt.giveXFF...))
			if rec.Code != http.StatusSeeOther || len(a.logins) != 1 {
				t.Fatalf("login: %d with %d attempts, want 303 and one", rec.Code, len(a.logins))
			}
			if want := "alice||" + tt.want; a.logins[0] != want {
				t.Errorf("login attempt = %q, want %q", a.logins[0], want)
			}
		})
	}
}
