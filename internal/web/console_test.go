package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// consolePanel is a fakePanel whose console the test drives.
type consolePanel struct {
	*fakePanel
	history    []byte
	live       chan []byte
	consoleErr error
	failOn     string // SendCommand fails with sendErr for this command
	sendErr    error

	mu       sync.Mutex
	commands []string
	ctxDone  chan struct{} // closed when the console's context ends
}

func newConsolePanel() *consolePanel {
	return &consolePanel{fakePanel: demoPanel(), live: make(chan []byte), ctxDone: make(chan struct{})}
}

func (c *consolePanel) Console(ctx context.Context, by panel.Actor, id int64) ([]byte, <-chan []byte, error) {
	if _, err := c.Server(ctx, by, id); err != nil {
		return nil, nil, err
	}
	context.AfterFunc(ctx, func() { close(c.ctxDone) })
	return c.history, c.live, c.consoleErr
}

func (c *consolePanel) SendCommand(_ context.Context, by panel.Actor, _ int64, cmd string) error {
	c.saw(by)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.commands = append(c.commands, cmd)
	if cmd == c.failOn {
		return c.sendErr
	}
	return nil
}

func (c *consolePanel) sent() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.commands...)
}

// startServer serves p the way Serve does, on a loopback port.
func startServer(t *testing.T, p Panel) string {
	t.Helper()
	return startConsole(t, p, &fakeAccounts{}, consoleRecheck)
}

// startConsole is startServer with accounts a and consoles that check
// their session and access every recheck.
func startConsole(t *testing.T, p Panel, a Accounts, recheck time.Duration) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = newHandler(Site{Port: port}, p, a, slog.New(slog.DiscardHandler), recheck)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// loggedIn adds the session cookie to a copy of header.
func loggedIn(header http.Header) http.Header {
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Add("Cookie", sessionCookie+"="+goodToken)
	return h
}

func dial(t *testing.T, addr, path string, header http.Header) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	header = loggedIn(header)
	conn, res, err := websocket.Dial(ctx, "ws://"+addr+path, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
		}
		t.Fatalf("dial %s: %v (status %d)", path, err, status)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func read(t *testing.T, conn *websocket.Conn) (websocket.MessageType, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return typ, string(data)
}

func TestConsoleStreamsHistoryAndLiveOutput(t *testing.T) {
	p := newConsolePanel()
	p.history = []byte("old line\n")
	addr := startServer(t, p)
	conn := dial(t, addr, "/servers/1/console", http.Header{"Origin": {"http://" + addr}})

	if typ, got := read(t, conn); typ != websocket.MessageBinary || got != "old line\n" {
		t.Errorf("first message = %v %q, want binary history", typ, got)
	}
	p.live <- []byte("new line\n")
	if typ, got := read(t, conn); typ != websocket.MessageBinary || got != "new line\n" {
		t.Errorf("live message = %v %q, want binary output", typ, got)
	}

	close(p.live) // the server exited
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Errorf("after the output ended: %v, want a normal close", err)
	}
}

func TestConsoleSendsCommands(t *testing.T) {
	p := newConsolePanel()
	p.failOn = "bad\ncommand"
	p.sendErr = fmt.Errorf("send command to server 1: %w", nodeapi.ErrInvalidCommand)
	addr := startServer(t, p)
	conn := dial(t, addr, "/servers/1/console", nil)
	ctx := context.Background()

	if err := conn.Write(ctx, websocket.MessageText, []byte("say hi")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte("bad\ncommand")); err != nil {
		t.Fatalf("write: %v", err)
	}
	typ, notice := read(t, conn)
	if typ != websocket.MessageText || !strings.Contains(notice, "use one line") {
		t.Errorf("notice = %v %q, want a text notice of the failure", typ, notice)
	}
	if got := p.sent(); len(got) != 2 || got[0] != "say hi" || got[1] != "bad\ncommand" {
		t.Errorf("commands = %q, want both passed to the panel as sent", got)
	}

	// A binary message is not a command: the connection is closed.
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("op me")); err != nil {
		t.Fatalf("write: %v", err)
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, _, err := conn.Read(readCtx); websocket.CloseStatus(err) != websocket.StatusUnsupportedData {
		t.Errorf("after a binary message: %v, want close status unsupported data", err)
	}
	if got := p.sent(); len(got) != 2 {
		t.Errorf("binary message reached the panel: %q", got)
	}
}

func TestConsoleEndsWithTheClient(t *testing.T) {
	p := newConsolePanel()
	addr := startServer(t, p)
	conn := dial(t, addr, "/servers/1/console", nil)
	if err := conn.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-p.ctxDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the console subscription outlived the client")
	}
}

func TestConsoleUnavailable(t *testing.T) {
	p := newConsolePanel()
	p.consoleErr = errors.New("node gone")
	addr := startServer(t, p)
	conn := dial(t, addr, "/servers/1/console", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Errorf("console error: %v, want close status internal error", err)
	}
}

func TestConsoleRefusals(t *testing.T) {
	p := newConsolePanel()
	addr := startServer(t, p)
	tests := []struct {
		name   string
		path   string
		header http.Header
		want   int
	}{
		{name: "no session", path: "/servers/1/console", header: http.Header{}, want: http.StatusUnauthorized},
		{name: "unknown server", path: "/servers/9/console", want: http.StatusNotFound},
		{name: "bad id", path: "/servers/x/console", want: http.StatusNotFound},
		{name: "foreign origin", path: "/servers/1/console", header: http.Header{"Origin": {"http://evil.example"}}, want: http.StatusForbidden},
		{name: "foreign host", path: "/servers/1/console", header: http.Header{"Host": {"evil.example"}}, want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			header := tt.header
			if header == nil {
				header = loggedIn(nil)
			} else if tt.name != "no session" {
				header = loggedIn(header)
			}
			opts := &websocket.DialOptions{HTTPHeader: header}
			if host := tt.header.Get("Host"); host != "" {
				opts.Host = host
			}
			conn, res, err := websocket.Dial(ctx, "ws://"+addr+tt.path, opts)
			if err == nil {
				_ = conn.CloseNow()
				t.Fatal("dial succeeded, want a refusal")
			}
			if res == nil || res.StatusCode != tt.want {
				t.Errorf("status = %v, want %d", res, tt.want)
			}
		})
	}
}

func TestServerPageHasConsole(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/1", false)
	wantBody(t, rec.Body.String(),
		`data-console-url="/servers/1/console"`,
		`<script src="/static/vendor/xterm/xterm.js" defer></script>`,
		`<script src="/static/js/console.js" defer></script>`,
		`<link rel="stylesheet" href="/static/vendor/xterm/xterm.css">`,
	)
	rec, _ = serve(demoPanel(), http.MethodGet, "/static/js/console.js", false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "FitAddon") {
		t.Errorf("console.js: status %d", rec.Code)
	}
}

// The Panel used by the pages must also stream consoles.
var _ Panel = (*panel.Service)(nil)

func TestCommandNotice(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		want    string
		wantLog bool
	}{
		{name: "invalid", err: fmt.Errorf("x: %w", nodeapi.ErrInvalidCommand), want: "use one line of at most 1024 bytes"},
		{name: "not running", err: fmt.Errorf("x: %w", nodeapi.ErrNotRunning), want: "the server is not running"},
		{name: "never started", err: fmt.Errorf("x: %w", nodeapi.ErrUnknownServer), want: "the server is not running"},
		{name: "other", err: errors.New("disk on fire at /secret"), want: "internal error", wantLog: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs strings.Builder
			p := &pages{log: slog.New(slog.NewTextHandler(&logs, nil))}
			got := p.commandNotice(1, tt.err)
			if !strings.HasPrefix(got, "command not sent: ") || !strings.Contains(got, tt.want) || strings.Contains(got, "/secret") {
				t.Errorf("notice = %q, want %q", got, tt.want)
			}
			if logged := strings.Contains(logs.String(), "disk on fire"); logged != tt.wantLog {
				t.Errorf("logged = %t, want %t", logged, tt.wantLog)
			}
		})
	}
}

func TestConsoleSendsShortHistory(t *testing.T) {
	p := newConsolePanel()
	p.history = []byte(">")
	conn := dial(t, startServer(t, p), "/servers/1/console", nil)
	if _, got := read(t, conn); got != ">" {
		t.Errorf("first message = %q, want the one-byte history", got)
	}
}

// TestConsoleClosesWhenAccessEnds checks that an open console closes once
// its session ends or its user loses access to the server, and not before.
func TestConsoleClosesWhenAccessEnds(t *testing.T) {
	tests := []struct {
		name string
		end  func(*fakeAccounts, *consolePanel)
	}{
		{name: "logout", end: func(a *fakeAccounts, _ *consolePanel) { a.ended.Store(true) }},
		{name: "role revoked", end: func(_ *fakeAccounts, p *consolePanel) { p.gone.Store(true) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, a := newConsolePanel(), &fakeAccounts{}
			addr := startConsole(t, p, a, 20*time.Millisecond)
			conn := dial(t, addr, "/servers/1/console", http.Header{"Origin": {"http://" + addr}})

			p.live <- []byte("still here\n") // a few rechecks pass first
			if _, got := read(t, conn); got != "still here\n" {
				t.Fatalf("live message = %q", got)
			}
			calls := func() int { p.fakePanel.mu.Lock(); defer p.fakePanel.mu.Unlock(); return len(p.actors) }
			start := calls()
			waitFor(t, func() bool { return calls() >= start+3 })
			p.live <- []byte("still here\n")
			if _, got := read(t, conn); got != "still here\n" {
				t.Fatalf("after some rechecks: %q, want the console still open", got)
			}

			tt.end(a, p)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Errorf("after the %s: %v, want a policy-violation close", tt.name, err)
			}
		})
	}
}

// TestConsoleAsksAsTheSessionsUser checks that the console and its commands
// go to the panel as the logged-in user, and that a refused command says why.
func TestConsoleAsksAsTheSessionsUser(t *testing.T) {
	p := newConsolePanel()
	p.failOn, p.sendErr = "stop", fmt.Errorf("server 1: %w", panel.ErrForbidden)
	addr := startServer(t, p)
	header := http.Header{"Origin": {"http://" + addr}, "Cookie": {sessionCookie + "=" + bobToken}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://"+addr+"/servers/1/console", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(ctx, websocket.MessageText, []byte("stop")); err != nil {
		t.Fatal(err)
	}
	if typ, got := read(t, conn); typ != websocket.MessageText || got != "command not sent: your role on this server only lets you watch" {
		t.Errorf("notice = %v %q", typ, got)
	}
	if !p.askedBy(panel.Session{User: bob}.Actor()) {
		t.Errorf("asked as %v, want bob", p.actors)
	}
}

// waitFor waits up to 5 s for cond to hold.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("timed out")
		}
	}
}
