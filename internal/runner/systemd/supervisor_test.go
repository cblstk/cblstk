package systemd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// fakemcPath is the fakemc binary built once by TestMain.
var fakemcPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "cblstk-fakemc-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakemcPath = filepath.Join(dir, "fakemc")
	build := exec.Command("go", "build", "-o", fakemcPath, "../testdata/fakemc")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fakemc:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

const (
	waitTimeout = 5 * time.Second
	doneLine    = `Done (0.050s)! For help`
)

// socketDir returns a short directory for a Unix socket: their paths are
// limited to 108 bytes, and a test's TempDir can be longer.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cblstk-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// newSupervisor returns a supervisor for fakemc with a template holding the
// jar and eula.txt, accepting this test's user on its console.
func newSupervisor(t *testing.T) *Supervisor {
	t.Helper()
	template := t.TempDir()
	writeFiles(t, template, map[string]string{jar: "", "eula.txt": "eula=true\n"})
	return &Supervisor{
		Spec:    runner.Spec{ID: 1, Dir: template, JavaPath: fakemcPath, Jar: jar, MemLimitMB: 512},
		World:   t.TempDir(),
		Socket:  filepath.Join(socketDir(t), SocketName),
		NodeUID: os.Getuid(),
		Log:     slog.New(slog.DiscardHandler),
	}
}

// result is what Run returned.
type result struct {
	code int
	err  error
}

// running is a supervisor running in the background.
type running struct {
	cancel  context.CancelFunc
	results chan result
	once    sync.Once
	res     result
}

// wait waits for Run to return, at most waitTimeout, and returns its result.
// It can be called any number of times.
func (r *running) wait(t *testing.T) result {
	t.Helper()
	r.once.Do(func() {
		select {
		case r.res = <-r.results:
		case <-time.After(waitTimeout):
			r.res = result{code: -100, err: errors.New("timed out waiting for Run to return")}
		}
	})
	if r.res.code == -100 {
		t.Fatal(r.res.err)
	}
	return r.res
}

// stop cancels the run and returns its result.
func (r *running) stop(t *testing.T) result {
	t.Helper()
	r.cancel()
	return r.wait(t)
}

// start runs sup until the test ends, and waits until its console accepts
// connections.
func start(t *testing.T, sup *Supervisor) *running {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, results: make(chan result, 1)}
	go func() {
		code, err := sup.Run(ctx)
		r.results <- result{code, err}
	}()
	t.Cleanup(func() { r.stop(t) })
	waitFor(t, func() bool {
		conn, err := net.Dial("unix", sup.Socket)
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	}, "the console socket")
	return r
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func dial(t *testing.T, sup *Supervisor) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", sup.Socket)
	if err != nil {
		t.Fatalf("dial console: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// readUntil reads from conn until what has been read holds want, and
// returns all of it.
func readUntil(t *testing.T, conn net.Conn, want string) string {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(waitTimeout))
	var got strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(got.String(), want) {
		n, err := conn.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			t.Fatalf("reading the console for %q: %v; got %q", want, err, got.String())
		}
	}
	return got.String()
}

// readToEOF reads from conn until the supervisor closes it, and returns what
// it read.
func readToEOF(t *testing.T, conn net.Conn) string {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(waitTimeout))
	data, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("reading the console to its end: %v; got %q", err, data)
	}
	return string(data)
}

func send(t *testing.T, conn net.Conn, line string) {
	t.Helper()
	if _, err := conn.Write([]byte(line)); err != nil {
		t.Fatalf("send %q: %v", line, err)
	}
}

func TestSupervisorConsole(t *testing.T) {
	sup := newSupervisor(t)
	start(t, sup)

	first := dial(t, sup)
	readUntil(t, first, doneLine)
	send(t, first, "say hi\n")
	readUntil(t, first, "command: say hi")
	_ = first.Close()

	// A new connection gets the history first, then live output.
	second := dial(t, sup)
	history := readUntil(t, second, "command: say hi")
	if !strings.Contains(history, doneLine) {
		t.Errorf("history %q lacks the Done line", history)
	}
	send(t, second, "say again\n")
	readUntil(t, second, "command: say again")
}

func TestSupervisorReplacesTheConnection(t *testing.T) {
	sup := newSupervisor(t)
	start(t, sup)
	first := dial(t, sup)
	readUntil(t, first, doneLine)

	second := dial(t, sup)
	readUntil(t, second, doneLine)
	readToEOF(t, first)

	send(t, second, "say still here\n")
	readUntil(t, second, "command: say still here")
}

func TestSupervisorRefusesOtherUsers(t *testing.T) {
	sup := newSupervisor(t)
	sup.NodeUID = os.Getuid() + 1
	start(t, sup)

	conn := dial(t, sup)
	if got := readToEOF(t, conn); got != "" {
		t.Errorf("a peer with another UID read %q, want nothing", got)
	}
}

func TestSupervisorRefusesBadCommands(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{name: "control code", line: "say \x1b[31mred\n"},
		{name: "empty line", line: "\n"},
		{name: "carriage return", line: "say a\r\n"},
		{name: "invalid utf-8", line: "say \xff\n"},
		{name: "over 1 KiB", line: "say " + strings.Repeat("a", 1100) + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sup := newSupervisor(t)
			start(t, sup)
			conn := dial(t, sup)
			readUntil(t, conn, doneLine)

			send(t, conn, tt.line)
			readToEOF(t, conn)

			// The server never got it, and the console still works.
			again := dial(t, sup)
			send(t, again, "say ok\n")
			history := readUntil(t, again, "command: say ok")
			if strings.Count(history, "command:") != 1 {
				t.Errorf("history %q holds another command", history)
			}
		})
	}
}

func TestSupervisorStopsWhenCanceled(t *testing.T) {
	sup := newSupervisor(t)
	r := start(t, sup)
	conn := dial(t, sup)
	readUntil(t, conn, doneLine)

	res := r.stop(t)

	if res.err != nil || res.code != 0 {
		t.Errorf("Run = %d, %v; want 0 and no error", res.code, res.err)
	}
	// The node gets the last output, then the end of the console.
	if rest := readToEOF(t, conn); !strings.Contains(rest, "Stopping the server") {
		t.Errorf("last output %q lacks the stop", rest)
	}
	if _, err := os.Lstat(sup.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket still there after Run: %v", err)
	}
}

func TestSupervisorPassesTheExitCodeOn(t *testing.T) {
	t.Setenv("FAKEMC_CRASH_AFTER", "300ms")
	sup := newSupervisor(t)
	r := start(t, sup)

	if res := r.wait(t); res.err != nil || res.code != 3 {
		t.Errorf("Run = %d, %v; want fakemc's 3 and no error", res.code, res.err)
	}
}

func TestExitStatus(t *testing.T) {
	tests := []struct{ code, want int }{
		{code: 0, want: 0},
		{code: 3, want: 3},
		{code: 143, want: 143},
		{code: -1, want: 1}, // killed by a signal
	}
	for _, tt := range tests {
		if got := exitStatus(tt.code); got != tt.want {
			t.Errorf("exitStatus(%d) = %d, want %d", tt.code, got, tt.want)
		}
	}
}

func TestSupervisorCopiesTheTemplateFirst(t *testing.T) {
	sup := newSupervisor(t)
	start(t, sup)
	wantTree(t, sup.World, map[string]string{jar: "", "eula.txt": "eula=true\n", templateMarker: ""})
}

func TestSupervisorTellsSystemdItIsReady(t *testing.T) {
	addr := filepath.Join(socketDir(t), "notify")
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notify.Close() }()
	sup := newSupervisor(t)
	sup.Notify = addr
	start(t, sup)

	_ = notify.SetReadDeadline(time.Now().Add(waitTimeout))
	buf := make([]byte, 256)
	n, err := notify.Read(buf)
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Errorf("notify socket got %q, %v; want READY=1", buf[:n], err)
	}
}

func TestSupervisorReplacesAStaleSocket(t *testing.T) {
	sup := newSupervisor(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: sup.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close() // leaves the socket file, as a killed supervisor would

	start(t, sup)
	readUntil(t, dial(t, sup), doneLine)
}

func TestSupervisorRefuses(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, sup *Supervisor)
	}{
		{name: "a file where the socket goes", setup: func(t *testing.T, sup *Supervisor) {
			writeFiles(t, filepath.Dir(sup.Socket), map[string]string{SocketName: "not a socket"})
		}},
		{name: "a java that does not exist", setup: func(_ *testing.T, sup *Supervisor) {
			sup.Spec.JavaPath = "/nonexistent/java"
		}},
		{name: "a template without the jar", setup: func(_ *testing.T, sup *Supervisor) {
			sup.Spec.Jar = "other.jar"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sup := newSupervisor(t)
			tt.setup(t, sup)
			before := readTree(t, filepath.Dir(sup.Socket))

			code, err := sup.Run(context.Background())

			if err == nil || code == 0 {
				t.Errorf("Run = %d, %v; want a failure", code, err)
			}
			wantTree(t, filepath.Dir(sup.Socket), before)
		})
	}
}
