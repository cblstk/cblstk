package alert

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

const (
	tries     = 3                // for each message
	timeout   = 10 * time.Second // of one request
	retryWait = 5 * time.Second  // between two tries
	maxWait   = time.Minute      // whatever a 429 says
	maxAnswer = 4 << 20          // bytes; Telegram's updates are the only big answer that is read
)

// Client sends messages. NewClient makes one.
//
// Its errors can be shown to an admin and logged: Client never puts the address
// that was called in them, which is a secret for most targets.
type Client struct {
	Transport http.RoundTripper // nil: http.DefaultTransport
	telegram  string            // the base URL of Telegram's API, which tests replace
}

// NewClient returns a client of the real Telegram.
func NewClient() *Client { return &Client{telegram: "https://api.telegram.org"} }

// Receiver is where a message can go: a Target, or a Browser with its key.
type Receiver interface {
	// String is what may be shown and logged of it.
	String() string
	// send sends m there once.
	send(ctx context.Context, c *Client, m Message) error
}

// refusal is an answer that isn't a success.
type refusal struct {
	status int
	why    string        // as Telegram or Apple says it, "" if nothing did
	wait   time.Duration // how long it wants no other request
	moved  int64         // the id that a Telegram group has now, 0 if that isn't why
}

func (r refusal) Error() string {
	if r.why != "" {
		return fmt.Sprintf("%d %s", r.status, r.why)
	}
	return strings.TrimSpace(fmt.Sprintf("%d %s", r.status, http.StatusText(r.status)))
}

// passes is whether the same request may work later.
func (r refusal) passes() bool {
	return r.status == http.StatusTooManyRequests || r.status >= http.StatusInternalServerError
}

// Send sends m to a receiver. It tries again when that may help, so it can take
// a few minutes to fail.
func (c *Client) Send(ctx context.Context, to Receiver, m Message) error {
	for left := tries - 1; ; left-- {
		err := c.Try(ctx, to, m)
		if err == nil || errors.Is(err, ErrGone) {
			return err
		}
		wait := retryWait
		if r, ok := errors.AsType[refusal](err); ok {
			if !r.passes() {
				return err
			}
			wait = min(max(r.wait, retryWait), maxWait)
		}
		if left == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// Try sends m to a receiver once, which takes 10 seconds at most, or 20 for a
// Telegram group that has moved: for someone who waits to see if it works.
func (c *Client) Try(ctx context.Context, to Receiver, m Message) error { return to.send(ctx, c, m) }

func (t Target) send(ctx context.Context, c *Client, m Message) error {
	switch t.Kind {
	case Telegram:
		return c.sendTelegram(ctx, t, m)
	case Ntfy:
		header := http.Header{"Title": {title}}
		if t.Secret != "" {
			header.Set("Authorization", "Bearer "+t.Secret)
		}
		return c.post(ctx, t.Address, header, []byte(m.Text()), nil)
	case JSON:
		return c.postJSON(ctx, t.Address, map[string]any{
			"event": m.Event, "server": m.Server, "time": m.At.UTC().Format(time.RFC3339), "text": m.Text(),
		}, nil)
	}
	return fmt.Errorf("unknown kind of target %q", t.Kind)
}

func (c *Client) postJSON(ctx context.Context, address string, body, answer any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return c.post(ctx, address, http.Header{"Content-Type": {"application/json"}}, data, answer)
}

// post sends body to address, and reads the answer into answer unless that is
// nil. A redirect is a refusal: it could lead anywhere.
func (c *Client) post(ctx context.Context, address string, header http.Header, body []byte, answer any) error {
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(limited, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return withoutAddress(err)
	}
	req.Header = header
	req.Header.Set("User-Agent", version.UserAgent)
	client := &http.Client{Transport: c.Transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		if limited.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("no answer in %v", timeout)
		}
		return withoutAddress(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return refused(resp)
	}
	if answer == nil {
		return nil
	}
	return decode(resp.Body, answer)
}

// withoutAddress is err without the address that net/http puts in front.
func withoutAddress(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}

// refused reads why resp is no success, from its header or as Telegram and
// Apple have it in the answer.
func refused(resp *http.Response) refusal {
	var said struct {
		Description string `json:"description"`
		Reason      string `json:"reason"`
		Parameters  struct {
			RetryAfter      int   `json:"retry_after"`
			MigrateToChatID int64 `json:"migrate_to_chat_id"`
		} `json:"parameters"`
	}
	_ = decode(resp.Body, &said) // others say something else, or nothing
	seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	seconds = min(max(seconds, said.Parameters.RetryAfter), int(maxWait/time.Second)) // more would overflow
	return refusal{
		status: resp.StatusCode, why: fmt.Sprintf("%.200s", cmp.Or(said.Description, said.Reason)),
		wait: time.Duration(seconds) * time.Second, moved: said.Parameters.MigrateToChatID,
	}
}

func decode(body io.Reader, into any) error {
	data, err := io.ReadAll(io.LimitReader(body, maxAnswer+1))
	if err != nil {
		return err
	}
	if len(data) > maxAnswer {
		return errors.New("the answer is too big")
	}
	return json.Unmarshal(data, into)
}
