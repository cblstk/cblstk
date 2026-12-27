package alert

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
)

const maxToken = 255 // bytes

// Errors of what an admin typed in.
var (
	ErrTopic = errors.New("invalid ntfy address: it ends with the topic's name, such as https://ntfy.sh/my-topic")
	ErrToken = errors.New("invalid token")
)

// Kind is how a Target gets its messages.
type Kind string

// The kinds.
const (
	Telegram Kind = "telegram"
	Ntfy     Kind = "ntfy"
	JSON     Kind = "json"
)

// Target is where messages go: ParseNtfy, ParseJSON and Client.FindChat make
// one.
type Target struct {
	Kind    Kind
	Address string // the URL that is called, which may hold a key, or a Telegram bot's username
	Secret  string // a Telegram bot's token, or ntfy's access token if it wants one
	Chat    int64  // the Telegram chat
}

// String is what may be shown of t: the bot's name or the host. It keeps
// everything else out of pages, logs and error messages.
func (t Target) String() string {
	if t.Kind == Telegram {
		return "@" + t.Address
	}
	return host(t.Address)
}

// host is the host in an address that was parsed before.
func host(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Host
}

// ParseJSON returns the target that gets messages as JSON at address. Its error
// is endpoint.ErrInvalid.
func ParseJSON(address string) (Target, error) {
	u, err := endpoint.Parse(address)
	if err != nil {
		return Target{}, err
	}
	return Target{Kind: JSON, Address: u.String()}, nil
}

var (
	ntfyTopic = regexp.MustCompile(`/[-_A-Za-z0-9]{1,64}$`)
	ntfyToken = regexp.MustCompile(`^[!-~]*$`)
)

// ParseNtfy returns the target for the ntfy topic at address, and the access
// token to publish there, "" if it wants none.
func ParseNtfy(address, token string) (Target, error) {
	u, err := endpoint.Parse(address)
	if err != nil {
		return Target{}, err
	}
	if !ntfyTopic.MatchString(u.EscapedPath()) || u.RawQuery != "" {
		return Target{}, ErrTopic
	}
	token = strings.TrimSpace(token)
	if len(token) > maxToken || !ntfyToken.MatchString(token) {
		return Target{}, ErrToken
	}
	return Target{Kind: Ntfy, Address: u.String(), Secret: token}, nil
}
