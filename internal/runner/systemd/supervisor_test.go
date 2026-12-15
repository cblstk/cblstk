package systemd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/console"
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

// testSup is a supervisor and the spec its node hands it.
type testSup struct {
	*Supervisor
	spec runner.Spec
}

// newSupervisor returns a supervisor for fakemc accepting this test's user,
// whose node hands it a template holding the jar and eula.txt.
func newSupervisor(t *testing.T) *testSup {
	t.Helper()
	template := t.TempDir()
	writeFiles(t, template, map[string]string{jar: "", "eula.txt": "eula=true\n"})
	return &testSup{
		Supervisor: &Supervisor{
			ID:      1,
			World:   t.TempDir(),
			Runtime: socketDir(t),
			NodeUID: os.Getuid(),
			Log:     slog.New(slog.DiscardHandler),
		},
		spec: runner.Spec{ID: 1, Dir: template, JavaPath: fakemcPath, Jar: jar, MemLimitMB: 512, Port: 25565},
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

// launch runs sup until the test ends.
func launch(t *testing.T, sup *testSup) *running {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel: cancel, results: make(chan result, 1)}
	go func() {
		code, err := sup.Run(ctx)
		r.results <- result{code, err}
	}()
	t.Cleanup(func() { r.stop(t) })
	return r
}

// provisionSup hands sup its spec and template as the node does, once its
// provision.sock answers.
func provisionSup(t *testing.T, sup *testSup) error {
	t.Helper()
	conn := dialWhenUp(t, sup.provisionPath())
	defer func() { _ = conn.Close() }()
	return Provision(conn, sup.spec)
}

// start runs sup until the test ends, provisions it, and waits until its
// console accepts connections.
func start(t *testing.T, sup *testSup) *running {
	t.Helper()
	r := launch(t, sup)
	if err := provisionSup(t, sup); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	_ = dialWhenUp(t, sup.consolePath()).Close()
	return r
}

// waitForSocket waits until the socket file at path exists, without
// connecting: a connection from the node's user would be taken as the node.
func waitForSocket(t *testing.T, path string) {
	t.Helper()
	waitFor(t, func() bool {
		info, err := os.Lstat(path)
		return err == nil && info.Mode().Type() == os.ModeSocket
	}, path)
}

// dialWhenUp dials the socket at path once it answers.
func dialWhenUp(t *testing.T, path string) net.Conn {
	t.Helper()
	var conn net.Conn
	waitFor(t, func() bool {
		var err error
		conn, err = net.Dial("unix", path)
		return err == nil
	}, path)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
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

func dial(t *testing.T, sup *testSup) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", sup.consolePath())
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
	launch(t, sup)

	// A peer that is not the node gets nothing, not even the request, and
	// the supervisor goes on waiting for the node.
	for range 2 {
		if got := readToEOF(t, dialWhenUp(t, sup.provisionPath())); got != "" {
			t.Errorf("a peer with another UID read %q, want nothing", got)
		}
	}
	wantTree(t, sup.World, map[string]string{})
}

func TestConsoleRefusesOtherUsers(t *testing.T) {
	path := filepath.Join(socketDir(t), SocketName)
	ln, err := listenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := console.NewBuffer(1024)
	buf.Append([]byte("history\n"))
	srv := newConsoleServer(ln, buf, nil, os.Getuid()+1, slog.New(slog.DiscardHandler))
	defer srv.close()

	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if got := readToEOF(t, conn); got != "" {
		t.Errorf("a peer with another UID read %q, want nothing", got)
	}
	buf.End()
}

func TestSupervisorTakesTheLongestCommand(t *testing.T) {
	sup := newSupervisor(t)
	start(t, sup)
	conn := dial(t, sup)
	readUntil(t, conn, doneLine)
	longest := "say " + strings.Repeat("a", console.MaxCommand-4)
	send(t, conn, longest+"\n")
	readUntil(t, conn, "command: "+longest)
}

// commandSink is a server that hands on the commands it gets, and fails
// the ones that start with "fail".
type commandSink struct {
	runner.Instance // nothing else is called
	got             chan string
}

func (c commandSink) SendCommand(cmd string) error {
	c.got <- cmd
	if strings.HasPrefix(cmd, "fail") {
		return errors.New("the server has gone")
	}
	return nil
}

func TestConsoleLogsACommandTheServerRefuses(t *testing.T) {
	path := filepath.Join(socketDir(t), SocketName)
	ln, err := listenSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := console.NewBuffer(1024)
	sink := commandSink{got: make(chan string, 2)}
	var log logs
	srv := newConsoleServer(ln, buf, sink, os.Getuid(), log.logger())
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	send(t, conn, "fail now\nsay ok\n")
	// The node's next command still goes through: the failure was the
	// server's, not the node's.
	for _, want := range []string{"fail now", "say ok"} {
		select {
		case got := <-sink.got:
			if got != want {
				t.Errorf("the server got %q, want %q", got, want)
			}
		case <-time.After(waitTimeout):
			t.Fatalf("the server did not get %q", want)
		}
	}
	buf.End()
	srv.close()
	if got := log.String(); strings.Count(got, `level=WARN msg="console command"`) != 1 || !strings.Contains(got, "the server has gone") {
		t.Errorf("logs = %q, want one warning with the failed command's error", got)
	}
}

func TestSplitNewlineAByteAtATime(t *testing.T) {
	// A command can arrive in pieces: part of a line waits for the rest. A
	// "\r" stays, for ValidCommand to refuse; a last line without a newline
	// is no command.
	lines := bufio.NewScanner(iotest.OneByteReader(strings.NewReader("say hi\nsay a\r\nlist\nno newline")))
	lines.Split(splitNewline)
	var got []string
	for lines.Scan() {
		got = append(got, lines.Text())
	}
	if want := []string{"say hi", "say a\r", "list"}; !slices.Equal(got, want) || lines.Err() != nil {
		t.Errorf("lines = %q, %v; want %q", got, lines.Err(), want)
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
		{name: "one byte over 1 KiB", line: "say " + strings.Repeat("a", console.MaxCommand-3) + "\n"},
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
	if _, err := os.Lstat(sup.consolePath()); !errors.Is(err, os.ErrNotExist) {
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

// With DynamicUser=, a system unit's StateDirectory is a symlink into
// /var/lib/private: /var/lib/cblstk-servers/1 -> ../private/cblstk-servers/1.
func TestSupervisorRunsInASymlinkedWorld(t *testing.T) {
	lib := t.TempDir()
	real := filepath.Join(lib, "private", "cblstk-servers", "1")
	link := filepath.Join(lib, "cblstk-servers", "1")
	for _, dir := range []string{real, filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../private/cblstk-servers/1", link); err != nil {
		t.Fatal(err)
	}
	sup := newSupervisor(t)
	sup.World = link
	start(t, sup)

	readUntil(t, dial(t, sup), doneLine)
	wantTree(t, real, map[string]string{jar: "", "eula.txt": "eula=true\n", templateMarker: ""})
}

func TestSupervisorRefusesAWorldThatIsNoDirectory(t *testing.T) {
	tests := []struct {
		name  string
		world func(t *testing.T) string
	}{
		{name: "missing", world: func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "missing")
		}},
		{name: "a file", world: func(t *testing.T) string {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"world": ""})
			return filepath.Join(dir, "world")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sup := newSupervisor(t)
			sup.World = tt.world(t)

			res := launch(t, sup).wait(t)

			if res.err == nil || !strings.HasPrefix(res.err.Error(), "world: ") || res.code != 1 {
				t.Errorf("Run = %d, %v; want 1 and a world error", res.code, res.err)
			}
			wantTree(t, sup.Runtime, map[string]string{})
		})
	}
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
	var log logs
	sup.Log = log.logger()
	r := start(t, sup)

	_ = notify.SetReadDeadline(time.Now().Add(waitTimeout))
	buf := make([]byte, 256)
	n, err := notify.Read(buf)
	if err != nil || string(buf[:n]) != "READY=1" {
		t.Errorf("notify socket got %q, %v; want READY=1", buf[:n], err)
	}
	r.stop(t)
	if strings.Contains(log.String(), "level=WARN") {
		t.Errorf("a READY=1 that reached systemd logged:\n%s", log.String())
	}
}

func TestSupervisorRunsWhenSystemdCannotBeTold(t *testing.T) {
	// The notify socket is systemd's; if it is gone, the server runs
	// anyway and the journal says why the start may time out.
	sup := newSupervisor(t)
	sup.Notify = filepath.Join(socketDir(t), "no-notify")
	var log logs
	sup.Log = log.logger()
	r := start(t, sup)
	readUntil(t, dial(t, sup), doneLine)
	r.stop(t)
	if got := log.String(); !strings.Contains(got, `level=WARN msg="telling systemd the server started"`) || !strings.Contains(got, "no-notify") {
		t.Errorf("logs = %q, want the failed notify as a warning", got)
	}
}

func TestSupervisorReplacesAStaleSocket(t *testing.T) {
	sup := newSupervisor(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: sup.consolePath(), Net: "unix"})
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
		setup func(t *testing.T, sup *testSup)
	}{
		{name: "a file where the console socket goes", setup: func(t *testing.T, sup *testSup) {
			writeFiles(t, sup.Runtime, map[string]string{SocketName: "not a socket"})
		}},
		{name: "a java that does not exist", setup: func(_ *testing.T, sup *testSup) {
			sup.spec.JavaPath = "/nonexistent/java"
		}},
		{name: "a template without the jar", setup: func(_ *testing.T, sup *testSup) {
			sup.spec.Jar = "other.jar"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sup := newSupervisor(t)
			tt.setup(t, sup)
			before := readTree(t, sup.Runtime)

			r := launch(t, sup)
			_ = provisionSup(t, sup) // fails, or the start after it does
			res := r.wait(t)

			if res.err == nil || res.code == 0 {
				t.Errorf("Run = %d, %v; want a failure", res.code, res.err)
			}
			wantTree(t, sup.Runtime, before)
		})
	}
}

func TestSupervisorWaitsForItsTemplate(t *testing.T) {
	addr := filepath.Join(socketDir(t), "notify")
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notify.Close() }()
	sup := newSupervisor(t)
	sup.Notify = addr
	launch(t, sup)
	waitForSocket(t, sup.provisionPath())

	// Before the node hands over the template: not ready, no java, no world.
	_ = notify.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 256)
	if n, err := notify.Read(buf); err == nil {
		t.Errorf("notify socket got %q before the template", buf[:n])
	}
	if _, err := os.Lstat(sup.consolePath()); err == nil {
		t.Error("console socket before the template")
	}
	wantTree(t, sup.World, map[string]string{})

	if err := provisionSup(t, sup); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	_ = notify.SetReadDeadline(time.Now().Add(waitTimeout))
	if n, err := notify.Read(buf); err != nil || string(buf[:n]) != "READY=1" {
		t.Errorf("notify socket got %q, %v; want READY=1", buf[:n], err)
	}
	if _, err := os.Lstat(sup.provisionPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("provision socket still there once the server runs: %v", err)
	}
}

func TestSupervisorStopsWhileWaitingForItsTemplate(t *testing.T) {
	sup := newSupervisor(t)
	r := launch(t, sup)
	waitForSocket(t, sup.provisionPath())

	res := r.stop(t)

	if !errors.Is(res.err, context.Canceled) || res.code != 1 {
		t.Errorf("Run = %d, %v; want 1 and the cancel", res.code, res.err)
	}
	wantTree(t, sup.Runtime, map[string]string{})
	wantTree(t, sup.World, map[string]string{})
}
