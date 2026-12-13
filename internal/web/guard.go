package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// contentSecurityPolicy allows only the panel's own scripts, styles, fonts,
// images and connections (including its WebSocket). xterm.js adds <style>
// elements, so inline styles are allowed; inline scripts and eval are not.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; img-src 'self'; font-src 'self'; " +
	"connect-src 'self'; object-src 'none'; base-uri 'none'; " +
	"form-action 'self'; frame-ancestors 'none'"

// guard protects every route, before any session is looked at: security
// headers on every response; 403 unless the Host is localhost or a
// loopback address on the listening port, or the public URL's host, which
// stops DNS rebinding; and
// 403 for a state-changing request or WebSocket upgrade that a browser
// sent from another origin, which stops cross-site requests, the login
// form's included.
func guard(next http.Handler, site Site) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if !site.allowsHost(r.Host) {
			http.Error(w, "forbidden: unknown host", http.StatusForbidden)
			return
		}
		if (unsafeMethod(r.Method) || isWebSocket(r)) && crossOrigin(r) {
			http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loopbackHost reports whether a Host header names this machine on port.
// A Host without a port means port 80.
func loopbackHost(host, port string) bool {
	name, p, err := net.SplitHostPort(host)
	if err != nil {
		name, p = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"), "80"
	}
	if p != port {
		return false
	}
	ip := net.ParseIP(name)
	return strings.EqualFold(name, "localhost") || (ip != nil && ip.IsLoopback())
}

func unsafeMethod(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// crossOrigin reports whether a browser sent r from another origin: by
// Fetch Metadata where the browser sends it, else by the Origin header.
// A request with neither comes from a non-browser client and is allowed.
func crossOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return false
	case "":
	default:
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || u.Host != r.Host
}
