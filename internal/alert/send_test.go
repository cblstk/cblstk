package alert

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// receiver answers the requests of a Client without a network, so that a test
// can have its own clock.
type receiver http.HandlerFunc

func (h receiver) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h(rec, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

func (h receiver) client() *Client {
	c := NewClient()
	c.Transport = h
	return c
}

var at = time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC)

func crash() Message { return Message{Event: Crashed, Server: "süd", ExitCode: 1, At: at} }

func bodyOf(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
	}
	return string(body)
}

func jsonOf(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal([]byte(bodyOf(t, r)), &got); err != nil {
		t.Error(err)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("it came as %q", ct)
	}
	return got
}

func TestSendJSON(t *testing.T) {
	calls := 0
	c := receiver(func(_ http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.String() != "https://ha.example/hook?k=1" || !strings.HasPrefix(r.UserAgent(), "cblstk (") {
			t.Errorf("got %s %s from %q", r.Method, r.URL, r.UserAgent())
		}
		want := map[string]any{"event": "server_crashed", "server": "süd", "time": "2026-12-26T10:30:00Z", "text": "süd crashed with exit code 1."}
		if got := jsonOf(t, r); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}).client()
	if err := c.Send(t.Context(), Target{Kind: JSON, Address: "https://ha.example/hook?k=1"}, crash()); err != nil || calls != 1 {
		t.Errorf("Send = %v after %d requests", err, calls)
	}
}

func TestSendNtfy(t *testing.T) {
	for _, tt := range []struct{ name, token, want string }{
		{name: "with a token", token: "tk_1", want: "Bearer tk_1"},
		{name: "without", token: "", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			c := receiver(func(_ http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost || r.URL.String() != "https://ntfy.sh/topic" || r.Header.Get("Title") != "cblstk" {
					t.Errorf("got %s %s with title %q", r.Method, r.URL, r.Header.Get("Title"))
				}
				if got := r.Header.Get("Authorization"); got != tt.want {
					t.Errorf("authorized by %q, want %q", got, tt.want)
				}
				if got := bodyOf(t, r); got != "süd crashed with exit code 1." {
					t.Errorf("got %q", got)
				}
			}).client()
			if err := c.Send(t.Context(), Target{Kind: Ntfy, Address: "https://ntfy.sh/topic", Secret: tt.token}, crash()); err != nil || calls != 1 {
				t.Errorf("Send = %v after %d requests", err, calls)
			}
		})
	}
}

var telegram = Target{Kind: Telegram, Address: "my_bot", Secret: "123:s3cret", Chat: -5}

func TestSendTelegram(t *testing.T) {
	calls := 0
	c := receiver(func(_ http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.String() != "https://api.telegram.org/bot123:s3cret/sendMessage" {
			t.Errorf("got %s %s", r.Method, r.URL)
		}
		want := map[string]any{"chat_id": -5.0, "text": "süd crashed with exit code 1."}
		if got := jsonOf(t, r); !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}).client()
	if err := c.Send(t.Context(), telegram, crash()); err != nil || calls != 1 {
		t.Errorf("Send = %v after %d requests", err, calls)
	}
}

// Telegram gives a group another id when it grows, and refuses the old one.
func TestSendToAGroupThatMoved(t *testing.T) {
	var chats []any
	c := receiver(func(w http.ResponseWriter, r *http.Request) {
		chat := jsonOf(t, r)["chat_id"]
		if chats = append(chats, chat); chat == -5.0 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"description":"group chat was upgraded","parameters":{"migrate_to_chat_id":-1007}}`))
		}
	}).client()
	if err := c.Send(t.Context(), telegram, crash()); err != nil || !reflect.DeepEqual(chats, []any{-5.0, -1007.0}) {
		t.Errorf("Send = %v, to %v", err, chats)
	}
}

// answers gives each request the next answer, and the last one from then on.
// It returns the client and when each request came.
func answers(t *testing.T, give ...http.HandlerFunc) (*Client, *[]time.Duration) {
	t.Helper()
	start, came := time.Now(), new([]time.Duration)
	return receiver(func(w http.ResponseWriter, r *http.Request) {
		answer := give[min(len(*came), len(give)-1)]
		*came = append(*came, time.Since(start))
		answer(w, r)
	}).client(), came
}

func status(code int, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(code)
	}
}

func telegramSays(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

func hangs(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func TestSendTriesAgain(t *testing.T) {
	hook := Target{Kind: JSON, Address: "https://ha.example/s3cret"}
	ok := status(http.StatusNoContent)
	tests := []struct {
		name     string
		to       Target
		give     []http.HandlerFunc
		wantCame []time.Duration
		wantErr  string // "" for none
	}{
		{name: "it works", to: hook, give: []http.HandlerFunc{ok}, wantCame: []time.Duration{0}},
		{name: "down, then up", to: hook, give: []http.HandlerFunc{status(502), ok}, wantCame: []time.Duration{0, retryWait}},
		{name: "always down", to: hook, give: []http.HandlerFunc{status(500)}, wantCame: []time.Duration{0, retryWait, 2 * retryWait}, wantErr: "500 Internal Server Error"},
		{name: "it hangs", to: hook, give: []http.HandlerFunc{hangs}, wantCame: []time.Duration{0, timeout + retryWait, 2 * (timeout + retryWait)}, wantErr: "no answer in 10s"},
		{name: "refused", to: hook, give: []http.HandlerFunc{status(403)}, wantCame: []time.Duration{0}, wantErr: "403 Forbidden"},
		{name: "a redirect", to: hook, give: []http.HandlerFunc{status(302, "Location", "https://evil.example/")}, wantCame: []time.Duration{0}, wantErr: "302 Found"},
		{name: "too many, says when", to: hook, give: []http.HandlerFunc{status(429, "Retry-After", "20"), ok}, wantCame: []time.Duration{0, 20 * time.Second}},
		{name: "too many, says nothing", to: hook, give: []http.HandlerFunc{status(429), ok}, wantCame: []time.Duration{0, retryWait}},
		{name: "too many, for a day", to: hook, give: []http.HandlerFunc{status(429, "Retry-After", "86400"), ok}, wantCame: []time.Duration{0, maxWait}},
		{name: "too many, for ages", to: hook, give: []http.HandlerFunc{status(429, "Retry-After", "9223372036854775807"), ok}, wantCame: []time.Duration{0, maxWait}},
		{name: "too many, in the past", to: hook, give: []http.HandlerFunc{status(429, "Retry-After", "-9"), ok}, wantCame: []time.Duration{0, retryWait}},
		{name: "Telegram says when", to: telegram, give: []http.HandlerFunc{telegramSays(429, `{"ok":false,"parameters":{"retry_after":30}}`), ok}, wantCame: []time.Duration{0, 30 * time.Second}},
		{name: "Telegram refuses", to: telegram, give: []http.HandlerFunc{telegramSays(403, `{"ok":false,"description":"Forbidden: bot was blocked by the user"}`)}, wantCame: []time.Duration{0}, wantErr: "403 Forbidden: bot was blocked by the user"},
		{name: "Telegram says no JSON", to: telegram, give: []http.HandlerFunc{telegramSays(400, `<html>`)}, wantCame: []time.Duration{0}, wantErr: "400 Bad Request"},
		{name: "a huge answer", to: telegram, give: []http.HandlerFunc{telegramSays(400, `{"description":"`+strings.Repeat("x", maxAnswer)+`"}`)}, wantCame: []time.Duration{0}, wantErr: "400 Bad Request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, came := answers(t, tt.give...)
				err := c.Send(t.Context(), tt.to, crash())
				if got := errText(err); got != tt.wantErr {
					t.Errorf("Send = %.200q, want %q", got, tt.wantErr)
				}
				if !reflect.DeepEqual(*came, tt.wantCame) {
					t.Errorf("requests after %v, want %v", *came, tt.wantCame)
				}
			})
		})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// An address is a secret: Go's errors have it whole.
func TestSendsErrorHasNoAddress(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	c := NewClient()
	c.telegram = gone.URL
	synctest.Test(t, func(t *testing.T) {
		for _, to := range []Target{telegram, {Kind: JSON, Address: gone.URL + "/s3cret?k=s3cret"}, {Kind: Ntfy, Address: gone.URL + "/s3cret", Secret: "s3cret"}} {
			err := c.Send(t.Context(), to, crash())
			if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "refused") {
				t.Errorf("Send = %v", err)
			}
		}
	})
}

func TestSendEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		c, came := answers(t, status(429, "Retry-After", "50"))
		start := time.Now()
		if err := c.Send(ctx, telegram, crash()); !errors.Is(err, context.DeadlineExceeded) || len(*came) != 1 || time.Since(start) != time.Second {
			t.Errorf("Send = %v after %v and %d requests", err, time.Since(start), len(*came))
		}
	})
}

func TestTryTriesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, came := answers(t, hangs)
		start := time.Now()
		if err := c.Try(t.Context(), telegram, crash()); errText(err) != "no answer in 10s" || len(*came) != 1 || time.Since(start) != timeout {
			t.Errorf("Try = %v after %v and %d requests", err, time.Since(start), len(*came))
		}
	})
}
