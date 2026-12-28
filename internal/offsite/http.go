package offsite

import (
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

const maxAnswer = 8 << 20 // bytes, of all but a file

// errHungUp is what net/http only calls an EOF.
var errHungUp = errors.New("the storage ended the connection")

// caller sends requests to storage that speaks HTTP.
type caller struct{ client *http.Client }

func newCaller(transport http.RoundTripper) caller {
	return caller{&http.Client{
		Transport: transport,
		// A redirect could lead anywhere, and not only the address says who asks.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// call is a request, sent once.
type call struct {
	method, address string
	body            io.Reader
	size            int64                                 // of body
	wait            time.Duration                         // without a byte sent or received; 0: idle
	prepare         func(*http.Request)                   // says who asks, and what else
	refused         func(status int, data []byte) refusal // reads an answer that isn't a success
}

// call sends r and returns the answer, if it is a success.
func (c caller) call(ctx context.Context, r call) (*http.Response, error) {
	limited, w := watch(ctx, cmp.Or(r.wait, idle))
	req, err := http.NewRequestWithContext(limited, r.method, r.address, nil)
	if err != nil {
		w.stop()
		return nil, withoutAddress(err)
	}
	r.prepare(req)
	req.Header.Set("User-Agent", version.UserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	if r.size > 0 {
		req.Body, req.ContentLength = io.NopCloser(watched{r.body, w}), r.size
	}
	resp, err := c.client.Do(req)
	if err != nil {
		defer w.stop()
		if err = withoutAddress(err); errors.Is(err, io.EOF) {
			err = errHungUp
		}
		return nil, w.why(err)
	}
	resp.Body = body{watched{resp.Body, w}, resp.Body}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		_ = resp.Body.Close()
		return nil, r.refused(resp.StatusCode, data)
	}
	return resp, nil
}

// refusal is an answer that isn't a success, with why, as S3 says it.
type refusal struct {
	XMLName xml.Name `xml:"Error"`
	status  int
	Code    string
	Message string
}

func (r refusal) Error() string {
	why := cmp.Or(r.Code, http.StatusText(r.status))
	if r.Message != "" {
		why += ": " + r.Message
	}
	return fmt.Sprintf("%d %.300s", r.status, why)
}

// passes is whether the same request may work later.
func (r refusal) passes() bool {
	return r.status == http.StatusTooManyRequests || r.status == http.StatusLocked || r.status >= http.StatusInternalServerError || r.Code == "RequestTimeout"
}

// answerPasses is whether the request that ended with err may work later: if the
// storage says so, or if it said nothing.
func answerPasses(err error) bool {
	r, ok := errors.AsType[refusal](err)
	return !ok || r.passes()
}

// withoutAddress is err without the address that net/http puts in front.
func withoutAddress(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}
