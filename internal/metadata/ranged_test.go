package metadata

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ranges serves file as a CDN does, and counts the requests.
func ranges(t *testing.T, file []byte) (url string, requests *int) {
	t.Helper()
	requests = new(int)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests++
		if got := r.Header.Get("Accept-Encoding"); got != "identity" || !strings.HasPrefix(r.UserAgent(), "cblstk (") {
			t.Errorf("asked for encoding %q as %q", got, r.UserAgent())
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(file))
	}))
	t.Cleanup(source.Close)
	return source.URL, requests
}

// aFile is size bytes that differ from their neighbours.
func aFile(size int) []byte {
	file := make([]byte, size)
	for i := range file {
		file[i] = byte(i ^ i>>8 ^ i>>16)
	}
	return file
}

func TestRanged(t *testing.T) {
	file := aFile(3*window + 5)
	tests := []struct {
		name         string
		off, n       int
		wantRequests int
		wantErr      error
	}{
		{name: "the start", off: 0, n: 10, wantRequests: 1},
		{name: "the middle", off: window + 7, n: 100, wantRequests: 1},
		{name: "exactly a window", off: 3, n: window, wantRequests: 1},
		{name: "more than a window", off: 3, n: window + 1, wantRequests: 2},
		{name: "all of it", off: 0, n: len(file), wantRequests: 4},
		{name: "the last byte", off: len(file) - 1, n: 1, wantRequests: 1},
		{name: "past the end", off: len(file) - 4, n: 10, wantRequests: 1, wantErr: io.EOF},
		{name: "after the end", off: len(file), n: 1, wantErr: io.EOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, requests := ranges(t, file)
			got := make([]byte, tt.n)
			n, err := (Client{}).Ranged(t.Context(), url, int64(len(file))).ReadAt(got, int64(tt.off))
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ReadAt: %v, want %v", err, tt.wantErr)
			}
			if want := file[tt.off:min(len(file), tt.off+tt.n)]; !bytes.Equal(got[:n], want) {
				t.Errorf("ReadAt read %d bytes, not the %d of the file", n, len(want))
			}
			if *requests != tt.wantRequests {
				t.Errorf("%d requests, want %d", *requests, tt.wantRequests)
			}
		})
	}
}

// TestRangedKeepsAWindow: reads close to each other are one request, and so
// are those at the end, where an archive has its directory.
func TestRangedKeepsAWindow(t *testing.T) {
	file := aFile(2 * window)
	url, requests := ranges(t, file)
	r := (Client{}).Ranged(t.Context(), url, int64(len(file)))
	for _, off := range []int{len(file) - 1, len(file) - 1000, window} {
		b := make([]byte, 1)
		if _, err := r.ReadAt(b, int64(off)); err != nil || b[0] != file[off] {
			t.Errorf("byte %d = %d, %v; want %d", off, b[0], err, file[off])
		}
	}
	if *requests != 1 {
		t.Errorf("%d requests, want 1", *requests)
	}
}

func TestRangedReadsOnlySoMuch(t *testing.T) {
	file := aFile(maxRanged + 1)
	url, _ := ranges(t, file)
	r := (Client{}).Ranged(t.Context(), url, int64(len(file)))
	if n, err := r.ReadAt(make([]byte, maxRanged), 0); err != nil || n != maxRanged {
		t.Fatalf("ReadAt = %d, %v; want all that is allowed", n, err)
	}
	if n, err := r.ReadAt(make([]byte, 1), maxRanged); err == nil || errors.Is(err, io.EOF) || n != 0 {
		t.Errorf("ReadAt of one byte more = %d, %v; want an error", n, err)
	}
}

func TestRangedRefuses(t *testing.T) {
	file := aFile(100)
	answer := func(contentRange string, code int, body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", contentRange)
			w.WriteHeader(code)
			_, _ = w.Write(body)
		}
	}
	tests := []struct {
		name string
		give http.HandlerFunc
		off  int64
		want error // nil: any but io.EOF
	}{
		{name: "the whole file", give: answer("", http.StatusOK, file)},
		{name: "another part", give: answer("bytes 1-99/100", http.StatusPartialContent, file[1:])},
		{name: "a file of another size", give: answer("bytes 0-99/101", http.StatusPartialContent, file)},
		{name: "a part cut short", give: answer("bytes 0-99/100", http.StatusPartialContent, file[:50])},
		{name: "another place", give: http.RedirectHandler("/elsewhere", http.StatusFound).ServeHTTP},
		{name: "nothing", give: http.NotFound, want: ErrNotFound},
		{name: "too many requests", give: answer("", http.StatusTooManyRequests, nil), want: ErrTooMany},
		{name: "a place before the file", give: answer("bytes 0-99/100", http.StatusPartialContent, file), off: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := httptest.NewServer(tt.give)
			defer source.Close()
			n, err := (Client{}).Ranged(t.Context(), source.URL, 100).ReadAt(make([]byte, 10), tt.off)
			if err == nil || errors.Is(err, io.EOF) || tt.want != nil && !errors.Is(err, tt.want) || n != 0 {
				t.Errorf("ReadAt = %d, %v; want %v", n, err, tt.want)
			}
		})
	}
}

func TestRangedStopsWithItsContext(t *testing.T) {
	url, _ := ranges(t, aFile(10))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Client{}).Ranged(ctx, url, 10).ReadAt(make([]byte, 1), 0); !errors.Is(err, context.Canceled) {
		t.Errorf("ReadAt = %v, want context.Canceled", err)
	}
}
