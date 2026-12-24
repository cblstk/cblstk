package metadata

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestGet(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.UserAgent(), "cblstk (") {
			t.Errorf("the source got %s from %q, want GET from cblstk", r.Method, r.UserAgent())
		}
		_, _ = w.Write([]byte("a document"))
	}))
	defer source.Close()
	if got, err := (Client{}).Get(t.Context(), source.URL); err != nil || string(got) != "a document" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

func TestPostJSON(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || string(body) != `{"a":1}` {
			t.Errorf("the source got %s %q as %q", r.Method, body, r.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer source.Close()
	if got, err := (Client{}).PostJSON(t.Context(), source.URL, map[string]int{"a": 1}); err != nil || string(got) != "{}" {
		t.Errorf("PostJSON = %q, %v", got, err)
	}
	if _, err := (Client{}).PostJSON(t.Context(), source.URL, func() {}); err == nil {
		t.Error("PostJSON of what is no JSON worked")
	}
}

func TestStatuses(t *testing.T) {
	tests := []struct {
		name string
		code int
		want error // nil: any error
	}{
		{name: "not found", code: http.StatusNotFound, want: ErrNotFound},
		{name: "rate limited", code: http.StatusTooManyRequests, want: ErrTooMany},
		{name: "down", code: http.StatusBadGateway},
		{name: "nothing in it", code: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tt.code) }))
			defer source.Close()
			_, err := (Client{}).Get(t.Context(), source.URL)
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("Get = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestSizeLimit(t *testing.T) {
	for name, tt := range map[string]struct {
		size    int
		wantErr bool
	}{
		"as big as allowed": {size: MaxBytes},
		"a byte more":       {size: MaxBytes + 1, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(make([]byte, tt.size))
			}))
			defer source.Close()
			if got, err := (Client{}).Get(t.Context(), source.URL); (err != nil) != tt.wantErr || !tt.wantErr && len(got) != tt.size {
				t.Errorf("Get = %d bytes, %v; want an error: %v", len(got), err, tt.wantErr)
			}
		})
	}
}

func TestStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Client{}).Get(ctx, "http://127.0.0.1:1/"); !errors.Is(err, context.Canceled) {
		t.Errorf("Get = %v, want context.Canceled", err)
	}
}

func TestStaysOnHTTPS(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer plain.Close()
	secure := httptest.NewTLSServer(plain.Config.Handler)
	defer secure.Close()
	for name, tt := range map[string]struct {
		to      string
		wantErr bool
	}{
		"to https": {to: secure.URL},
		"to http":  {to: plain.URL, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			source := httptest.NewTLSServer(http.RedirectHandler(tt.to, http.StatusFound))
			defer source.Close()
			c := Client{Transport: source.Client().Transport} // it trusts every httptest server
			if _, err := c.Get(t.Context(), source.URL); (err != nil) != tt.wantErr {
				t.Errorf("Get = %v, want an error: %v", err, tt.wantErr)
			}
		})
	}
}

func TestRedirectsEnd(t *testing.T) {
	via := func(n int) []*http.Request {
		return slices.Repeat([]*http.Request{httptest.NewRequest(http.MethodGet, "https://a.example/", nil)}, n)
	}
	if err := checkRedirect(via(1)[0], via(maxRedirects)); err != nil {
		t.Errorf("redirect %d = %v, want it followed", maxRedirects, err)
	}
	if err := checkRedirect(via(1)[0], via(maxRedirects+1)); err == nil {
		t.Errorf("redirect %d is followed, want an error", maxRedirects+1)
	}
}

// TestOpen: a file is passed on as it comes, and only if it says how big it
// is, is no bigger than asked for, and is where it should be.
func TestOpen(t *testing.T) {
	const limit = 10
	mux := http.NewServeMux()
	mux.HandleFunc("/ten", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept-Encoding"); got != "identity" || !strings.HasPrefix(r.UserAgent(), "cblstk (") {
			t.Errorf("asked for encoding %q as %q", got, r.UserAgent())
		}
		_, _ = w.Write([]byte("0123456789"))
	})
	mux.HandleFunc("/one", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("0")) })
	mux.HandleFunc("/eleven", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("0123456789a")) })
	mux.HandleFunc("/unknown", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("0"))
		_ = http.NewResponseController(w).Flush()
	})
	mux.HandleFunc("/empty", func(http.ResponseWriter, *http.Request) {})
	mux.Handle("/moved", http.RedirectHandler("/ten", http.StatusFound))
	source := httptest.NewServer(mux)
	defer source.Close()

	body, size, err := (Client{}).Open(t.Context(), source.URL+"/ten", limit)
	if err != nil || size != limit {
		t.Fatalf("Open = %d bytes, %v; want %d", size, err, limit)
	}
	if got, err := io.ReadAll(body); err != nil || string(got) != "0123456789" {
		t.Errorf("it holds %q, %v", got, err)
	}
	if err := body.Close(); err != nil {
		t.Error(err)
	}
	if body, size, err := (Client{}).Open(t.Context(), source.URL+"/one", limit); err != nil || size != 1 {
		t.Errorf("Open of one byte = %d bytes, %v", size, err)
	} else {
		_ = body.Close()
	}
	gone := httptest.NewServer(mux)
	gone.Close()
	for _, url := range []string{source.URL + "/eleven", source.URL + "/unknown", source.URL + "/empty", source.URL + "/moved", gone.URL + "/ten", "https://a b/"} {
		if body, size, err := (Client{}).Open(t.Context(), url, limit); err == nil || body != nil || size != 0 {
			t.Errorf("Open of %s = %v, %d bytes, %v; want only an error", url, body, size, err)
		}
	}
	if _, _, err := (Client{}).Open(t.Context(), source.URL+"/none", limit); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open of nothing: %v, want ErrNotFound", err)
	}
}
