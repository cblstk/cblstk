package web

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Site is where browsers reach the panel.
type Site struct {
	Port   string    // the listening TCP port: loopback Hosts on it are allowed
	Public PublicURL // the reverse proxy's URL; zero when there is none
	// Socket means the panel listens on a Unix socket that only the
	// reverse proxy can open. It needs Public.
	Socket bool
}

// socketClient is the login limiter's key on the socket for a request
// without a usable X-Forwarded-For entry: the proxy's own requests.
const socketClient = "unix"

// allowsHost reports whether a request's Host header names the panel:
// the public URL's host, or, on TCP, this machine on the listening port.
// Only the proxy reaches the socket, and it passes on the browser's Host.
func (s Site) allowsHost(host string) bool {
	if !s.Public.IsZero() && strings.EqualFold(host, s.Public.host) {
		return true
	}
	return !s.Socket && loopbackHost(host, s.Port)
}

// behindProxy reports whether a TLS reverse proxy serves the panel.
func (s Site) behindProxy() bool {
	return !s.Public.IsZero()
}

// origin is where browsers reach the panel, as a provider or a device knows it:
// the public URL, or the address r came to without one. ok is false if r came
// to another than that.
func (s Site) origin(r *http.Request) (origin string, ok bool) {
	if !s.behindProxy() {
		return "http://" + strings.ToLower(r.Host), true
	}
	return s.Public.String(), strings.EqualFold(r.Host, s.Public.host)
}

// PublicURL is the https URL a TLS reverse proxy serves the panel on. The
// zero value means there is none: the panel is reached on loopback only.
type PublicURL struct {
	host string // lowercase, with the port only if it is not 443: as browsers send Host
}

// errPublicURL is why a public URL is refused.
var errPublicURL = errors.New("must be https://host or https://host:port, with no path, query or user")

// ParsePublicURL reads s, an https URL with a host and, at most, a port and
// a trailing slash. An empty s is the zero PublicURL.
func ParsePublicURL(s string) (PublicURL, error) {
	if s == "" {
		return PublicURL{}, nil
	}
	// s must be https:// and its own host, which leaves out a user, a
	// path, a query and a fragment: whatever the parser makes of them.
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || !strings.EqualFold(strings.TrimSuffix(s, "/"), "https://"+u.Host) {
		return PublicURL{}, fmt.Errorf("public URL %q: %w", s, errPublicURL)
	}
	host, err := browserHost(u)
	if err != nil {
		return PublicURL{}, fmt.Errorf("public URL %q: %w", s, err)
	}
	return PublicURL{host: host}, nil
}

// browserHost is u's host as a browser sends it in Host: lowercase, and
// without the port if it is https's own, 443.
func browserHost(u *url.URL) (string, error) {
	host := strings.ToLower(u.Host)
	port := u.Port()
	if port == "" || port == "443" {
		return strings.TrimSuffix(host, ":443"), nil
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("port %s is out of range", port)
	}
	return host, nil
}

// IsZero reports whether u is the zero PublicURL: no reverse proxy.
func (u PublicURL) IsZero() bool { return u.host == "" }

func (u PublicURL) String() string {
	if u.IsZero() {
		return ""
	}
	return "https://" + u.host
}

// clientIP is the address the request came from, for the login limiter.
// Behind the reverse proxy, a request from loopback, or any request on the
// socket, is from the proxy, and the client is the right-most
// X-Forwarded-For entry: the one the proxy added, which the client cannot
// choose. A missing or malformed entry leaves the proxy's address.
func clientIP(r *http.Request, site Site) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr) // net/http sets host:port on TCP
	switch ip := net.ParseIP(host); {
	case site.Socket:
		host = socketClient
	case !site.behindProxy() || ip == nil || !ip.IsLoopback():
		return host
	}
	values := r.Header.Values("X-Forwarded-For")
	if len(values) == 0 {
		return host
	}
	last := values[len(values)-1]
	if ip := net.ParseIP(strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])); ip != nil {
		return ip.String()
	}
	return host
}
