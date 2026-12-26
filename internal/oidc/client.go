package oidc

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/coreos/go-oidc/v3/oidc"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

const (
	maxBytes     = 256 << 10 // of one answer
	maxRedirects = 5
)

// Client reaches providers: over https only, and with a limit on how long and
// how big an answer may be. The zero value works.
type Client struct {
	Transport http.RoundTripper // nil: http.DefaultTransport
}

// context returns a context with which the library uses c, for one step of a
// login.
func (c Client) context(ctx context.Context) (context.Context, context.CancelFunc) {
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	// The library fetches keys without ctx's deadline, so the client has one too.
	return oidc.ClientContext(ctx, &http.Client{Transport: bounded{next}, Timeout: timeout, CheckRedirect: checkRedirect}), cancel
}

// checkRedirect follows a redirect of what is only read. The other request, for
// a token, carries the client's secret, which is for no other address.
func checkRedirect(_ *http.Request, via []*http.Request) error {
	switch {
	case via[0].Method != http.MethodGet:
		return errors.New("a redirect of a request with a secret")
	case len(via) > maxRedirects:
		return fmt.Errorf("more than %d redirects", maxRedirects)
	}
	return nil
}

// bounded refuses every request that isn't https, redirects included, and cuts
// off answers of more than maxBytes.
type bounded struct {
	next http.RoundTripper
}

func (b bounded) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, fmt.Errorf("%s is not https", req.URL.Redacted())
	}
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", version.UserAgent)
	resp, err := b.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = http.MaxBytesReader(nil, resp.Body, maxBytes)
	return resp, nil
}
