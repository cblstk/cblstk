// Package endpoint reads the addresses that an admin types in for cblstk to
// call: places for alerts, and storage for off-site backups.
package endpoint

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// MaxLen is how long an address can be, in bytes.
const MaxLen = 2048

// ErrInvalid is Parse's error. It doesn't repeat the address, which can be a
// secret.
var ErrInvalid = errors.New("invalid address: use https://, or http:// for a program on this machine")

// Parse reads an address that can be called without anyone on the way reading
// what is sent: https, or http to this machine.
func Parse(address string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || len(address) > MaxLen || u.Hostname() == "" || u.Fragment != "" {
		return nil, ErrInvalid
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname())) {
		return nil, ErrInvalid
	}
	return u, nil
}

func loopback(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}
