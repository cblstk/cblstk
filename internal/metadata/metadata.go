package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

const (
	// MaxBytes caps one response.
	MaxBytes     = 16 << 20
	timeout      = 20 * time.Second
	openTimeout  = 2 * time.Minute // of a file, as fast as its reader takes it
	maxRedirects = 5
)

// Errors of a source that answers, but not with the document.
var (
	// ErrNotFound means the source has no such document.
	ErrNotFound = errors.New("404 Not Found")
	// ErrTooMany means the source wants fewer requests for a while.
	ErrTooMany = errors.New("429 Too Many Requests")
)

// Client reads documents. The zero value works.
type Client struct {
	Transport http.RoundTripper // nil: http.DefaultTransport
}

// Get returns the document at url.
func (c Client) Get(ctx context.Context, url string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, url, nil)
}

// PostJSON sends query as JSON to url and returns the answer.
func (c Client) PostJSON(ctx context.Context, url string, query any) ([]byte, error) {
	body, err := json.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("post %s: %w", url, err)
	}
	return c.do(ctx, http.MethodPost, url, body)
}

// Open returns the file at url, of at most limit bytes, and how many it has.
// It is not kept in memory, and is only what is at url: a redirect is an
// error, and so is a file that doesn't say how big it is.
func (c Client) Open(ctx context.Context, url string, limit int64) (body io.ReadCloser, size int64, err error) {
	resp, err := c.file(ctx, url, "")
	if err != nil {
		return nil, 0, err
	}
	err = answered(resp)
	if size = resp.ContentLength; err == nil && (size < 1 || size > limit) {
		err = fmt.Errorf("a file of %d bytes, not 1 to %d", size, limit)
	}
	if err != nil {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("open %s: %w", url, err)
	}
	return resp.Body, size, nil
}

// file asks for the file at url, or for the part of it that ranges says, and
// follows no redirect.
func (c Client) file(ctx context.Context, url, ranges string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", version.UserAgent)
	req.Header.Set("Accept-Encoding", "identity") // compressed, it has another size
	if ranges != "" {
		req.Header.Set("Range", ranges)
	}
	client := &http.Client{Transport: c.Transport, Timeout: openTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return client.Do(req)
}

func (c Client) do(ctx context.Context, method, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", version.UserAgent)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Transport: c.Transport, Timeout: timeout, CheckRedirect: checkRedirect}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := read(resp)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, url, err)
	}
	return data, nil
}

// answered is why resp is not what was asked for, if it isn't.
func answered(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusTooManyRequests:
		return ErrTooMany
	default:
		return errors.New(resp.Status)
	}
}

// read returns the document in resp.
func read(resp *http.Response) ([]byte, error) {
	if err := answered(resp); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, errors.New("the response is too big")
	}
	return data, nil
}

// checkRedirect keeps a request that started on https there: a document
// says which hash a download must have.
func checkRedirect(req *http.Request, via []*http.Request) error {
	switch {
	case len(via) > maxRedirects:
		return fmt.Errorf("more than %d redirects", maxRedirects)
	case via[0].URL.Scheme == "https" && req.URL.Scheme != "https":
		return fmt.Errorf("a redirect from https to %s", req.URL)
	}
	return nil
}
