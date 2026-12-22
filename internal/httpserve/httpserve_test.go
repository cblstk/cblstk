package httpserve

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// TestRun checks that a request that is open when the server is told to stop
// still gets its answer.
func TestRun(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, "done")
	})}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, ln, srv) }()
	resp, err := http.Get("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, err := io.ReadAll(resp.Body); err != nil || string(body) != "done" {
		t.Errorf("answer = %q, %v; want done", body, err)
	}
	if err := <-done; err != nil {
		t.Errorf("Run = %v, want nil after a clean stop", err)
	}
	if srv.ReadHeaderTimeout == 0 {
		t.Error("a client may take forever to send its headers")
	}
}

func TestRun_ListenerFails(t *testing.T) {
	ln := listen(t)
	_ = ln.Close()
	if err := Run(t.Context(), ln, &http.Server{}); err == nil {
		t.Error("Run on a closed listener = nil, want an error")
	}
}
