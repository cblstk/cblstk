package runner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
)

// fakemcPath is the fakemc binary built once by TestMain.
var fakemcPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "cblstk-fakemc-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	fakemcPath = filepath.Join(dir, "fakemc")
	build := exec.Command("go", "build", "-o", fakemcPath, "./testdata/fakemc")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fakemc:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// newServerDir makes a servers root with one server directory holding a jar.
func newServerDir(t *testing.T) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	dir = filepath.Join(root, "test")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "server.jar"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	return root, dir
}

func newRunner(root string) *Process {
	return &Process{Root: root, KillGrace: 500 * time.Millisecond}
}

func fakeSpec(dir string) Spec {
	return Spec{
		Dir:         dir,
		JavaPath:    fakemcPath,
		JavaArgs:    []string{"-XX:+UseG1GC"},
		Jar:         "server.jar",
		MemLimitMB:  512,
		Port:        25565,
		StopTimeout: 500 * time.Millisecond,
	}
}

// console collects an instance's output so tests can wait for text.
type console struct {
	mu      sync.Mutex
	buf     strings.Builder
	changed chan struct{} // closed and replaced on every write
	closed  chan struct{}
	empty   int // chunks of length 0, which Output must never send
}

func collect(inst Instance) *console {
	c := &console{changed: make(chan struct{}), closed: make(chan struct{})}
	go func() {
		defer close(c.closed)
		for chunk := range inst.Output() {
			c.mu.Lock()
			if len(chunk) == 0 {
				c.empty++
			}
			c.buf.Write(chunk)
			close(c.changed)
			c.changed = make(chan struct{})
			c.mu.Unlock()
		}
	}()
	return c
}

func (c *console) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		c.mu.Lock()
		got, changed := c.buf.String(), c.changed
		c.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		select {
		case <-changed:
		case <-c.closed:
			c.mu.Lock()
			got = c.buf.String()
			c.mu.Unlock()
			if !strings.Contains(got, want) {
				t.Fatalf("output ended without %q:\n%s", want, got)
			}
			return
		case <-deadline:
			t.Fatalf("timed out waiting for %q in:\n%s", want, got)
		}
	}
}

func start(t *testing.T, spec Spec, root string) (Instance, *console) {
	t.Helper()
	return startOn(t, newRunner(root), spec)
}

func startOn(t *testing.T, r *Process, spec Spec) (Instance, *console) {
	t.Helper()
	inst, err := r.Start(t.Context(), spec)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = inst.Stop(ctx)
		// Whatever the code under test did, leave no process of the group behind.
		_ = syscall.Kill(-inst.(*process).pid(), syscall.SIGKILL)
	})
	return inst, collect(inst)
}

func waitExit(t *testing.T, inst Instance) int {
	t.Helper()
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := inst.Wait()
		done <- result{code, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Wait: %v", r.err)
		}
		return r.code
	case <-time.After(10 * time.Second):
		t.Fatal("process did not exit")
		return 0
	}
}

func TestProcessLifecycle(t *testing.T) {
	root, dir := newServerDir(t)
	before := time.Now()
	inst, out := start(t, fakeSpec(dir), root)
	after := time.Now()

	out.waitFor(t, "args: -XX:+UseG1GC -Xmx512M -jar server.jar --port 25565 nogui")
	out.waitFor(t, "stderr is captured")
	out.waitFor(t, `Done (0.050s)! For help`)

	stats, err := inst.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.RSSBytes <= 0 {
		t.Errorf("Stats().RSSBytes = %d, want > 0", stats.RSSBytes)
	}
	if stats.StartedAt.Before(before) || stats.StartedAt.After(after) {
		t.Errorf("Stats().StartedAt = %s, want the start, between %s and %s", stats.StartedAt, before, after)
	}
	if stats.CPUTime < 0 {
		t.Errorf("Stats().CPUTime = %s, want >= 0", stats.CPUTime)
	}

	if err := inst.SendCommand("say hi"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	out.waitFor(t, "command: say hi")
	if err := inst.SendCommand("hash"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	out.waitFor(t, "#") // a single-byte write must come through

	if err := inst.Stop(t.Context()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	out.waitFor(t, "Stopping the server")
	if code := waitExit(t, inst); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if code := waitExit(t, inst); code != 0 {
		t.Errorf("second Wait exit code = %d, want 0", code)
	}
	if _, err := inst.Stats(); !errors.Is(err, ErrExited) {
		t.Errorf("Stats after exit = %v, want ErrExited", err)
	}
	if err := inst.SendCommand("say late"); !errors.Is(err, ErrExited) {
		t.Errorf("SendCommand after exit = %v, want ErrExited", err)
	}
	<-out.closed
	if out.empty > 0 {
		t.Errorf("Output sent %d empty chunks", out.empty)
	}
}

func TestProcessSmallestMemoryLimit(t *testing.T) {
	root, dir := newServerDir(t)
	spec := fakeSpec(dir)
	spec.MemLimitMB = 1
	_, out := start(t, spec, root)
	out.waitFor(t, "-Xmx1M -jar server.jar")
}

func TestOrDefault(t *testing.T) {
	const def = time.Minute
	tests := []struct {
		give time.Duration
		want time.Duration
	}{
		{give: 0, want: def},
		{give: -time.Second, want: def},
		{give: time.Nanosecond, want: time.Nanosecond},
		{give: 2 * time.Second, want: 2 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.give.String(), func(t *testing.T) {
			if got := orDefault(tt.give, def); got != tt.want {
				t.Errorf("orDefault(%v, %v) = %v, want %v", tt.give, def, got, tt.want)
			}
		})
	}
}

func TestProcessStopEscalation(t *testing.T) {
	tests := []struct {
		name     string
		giveEnv  map[string]string
		wantCode int
	}{
		{
			name:     "stop command ignored, SIGTERM ends it",
			giveEnv:  map[string]string{"FAKEMC_IGNORE_STOP": "1", "FAKEMC_CHILD": "1"},
			wantCode: 143,
		},
		{
			name:     "stop and SIGTERM ignored, SIGKILL ends it",
			giveEnv:  map[string]string{"FAKEMC_IGNORE_STOP": "1", "FAKEMC_IGNORE_TERM": "1", "FAKEMC_CHILD": "1"},
			wantCode: -1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.giveEnv {
				t.Setenv(k, v)
			}
			root, dir := newServerDir(t)
			inst, out := start(t, fakeSpec(dir), root)
			out.waitFor(t, "child running")
			out.waitFor(t, "Done (")

			// Two concurrent Stops must both return once the process is gone.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			errs := make(chan error, 2)
			for range 2 {
				go func() { errs <- inst.Stop(ctx) }()
			}
			for range 2 {
				if err := <-errs; err != nil {
					t.Errorf("Stop: %v", err)
				}
			}
			if code := waitExit(t, inst); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			// The child shares the output pipe, so Output only closes once the
			// signal reached the whole process group.
			select {
			case <-out.closed:
			case <-time.After(10 * time.Second):
				t.Error("Output() still open: the child outlived the stop")
			}
		})
	}
}

func TestProcessStopHonoursContext(t *testing.T) {
	t.Setenv("FAKEMC_IGNORE_STOP", "1")
	root, dir := newServerDir(t)
	spec := fakeSpec(dir)
	spec.StopTimeout = 5 * time.Second
	inst, out := start(t, spec, root)
	out.waitFor(t, "Done (")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := inst.Stop(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Stop with canceled ctx = %v, want context.Canceled", err)
	}
}

func TestProcessCrash(t *testing.T) {
	t.Setenv("FAKEMC_CRASH_AFTER", "100ms")
	root, dir := newServerDir(t)
	inst, out := start(t, fakeSpec(dir), root)
	out.waitFor(t, "crashing")
	if code := waitExit(t, inst); code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
}

func TestProcessOutputClosesAfterExit(t *testing.T) {
	t.Setenv("FAKEMC_CRASH_AFTER", "100ms")
	root, dir := newServerDir(t)
	_, out := start(t, fakeSpec(dir), root)
	select {
	case <-out.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Output() did not close after the process exited")
	}
}

func TestProcessStartRefusesBadSpecs(t *testing.T) {
	root, dir := newServerDir(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "server.jar"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(root, "escape")
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.jar"), 0o750); err != nil {
		t.Fatal(err)
	}
	// A real jar one level down, so only the file-name check can reject "lib/server.jar".
	if err := os.Mkdir(filepath.Join(dir, "lib"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib", "server.jar"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	// A jar in the root too, so "dir is the root itself" can only fail on the dir check.
	if err := os.WriteFile(filepath.Join(root, "server.jar"), nil, 0o640); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		give func(*Spec)
	}{
		{name: "dir outside root", give: func(s *Spec) { s.Dir = outside }},
		{name: "dir is the root itself", give: func(s *Spec) { s.Dir = root }},
		{name: "dir escapes through a symlink", give: func(s *Spec) { s.Dir = escape }},
		{name: "dir escapes with dot-dot", give: func(s *Spec) { s.Dir = filepath.Join(root, "test", "..", "..", filepath.Base(outside)) }},
		{name: "dir missing", give: func(s *Spec) { s.Dir = filepath.Join(root, "missing") }},
		{name: "jar with a path", give: func(s *Spec) { s.Jar = "../server.jar" }},
		{name: "jar with a subdir", give: func(s *Spec) { s.Jar = "lib/server.jar" }},
		{name: "jar missing", give: func(s *Spec) { s.Jar = "missing.jar" }},
		{name: "jar is a directory", give: func(s *Spec) { s.Jar = "sub.jar" }},
		{name: "jar empty", give: func(s *Spec) { s.Jar = "" }},
		{name: "jar is dot-dot", give: func(s *Spec) { s.Jar = ".." }},
		{name: "no memory limit", give: func(s *Spec) { s.MemLimitMB = 0 }},
		{name: "negative memory limit", give: func(s *Spec) { s.MemLimitMB = -1 }},
		{name: "no java path", give: func(s *Spec) { s.JavaPath = "" }},
		{name: "no port", give: func(s *Spec) { s.Port = 0 }},
		{name: "port too high", give: func(s *Spec) { s.Port = 65536 }},
		{name: "args file outside the directory", give: func(s *Spec) { s.ArgsFile = "libraries/../../unix_args.txt" }},
		{name: "absolute args file", give: func(s *Spec) { s.ArgsFile = "/libraries/unix_args.txt" }},
		{name: "args file outside libraries", give: func(s *Spec) { s.ArgsFile = "config/unix_args.txt" }},
		{name: "args file out of libraries", give: func(s *Spec) { s.ArgsFile = "libraries/../unix_args.txt" }},
		{name: "another args file", give: func(s *Spec) { s.ArgsFile = "libraries/win_args.txt" }},
		{name: "args file named like one", give: func(s *Spec) { s.ArgsFile = "libraries/not_unix_args.txt" }},
		{name: "java not found", give: func(s *Spec) { s.JavaPath = "cblstk-no-such-java" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := fakeSpec(dir)
			tt.give(&spec)
			inst, err := newRunner(root).Start(t.Context(), spec)
			if err == nil {
				_ = inst.Stop(t.Context())
				t.Fatal("Start succeeded, want an error")
			}
			if !errors.Is(err, ErrInvalidSpec) {
				t.Errorf("Start error = %v, want ErrInvalidSpec", err)
			}
		})
	}
}

func TestParseCPUTime(t *testing.T) {
	// /proc/<pid>/stat, with utime 250 and stime 50 (fields 14 and 15), in
	// ticks of 1/100 s.
	const rest = " S 1 2 3 0 -1 4194304 100 0 0 0 250 50 0 0 20 0 30 0 12345 1000 200"
	tests := []struct {
		name    string
		give    string
		want    time.Duration
		wantErr bool
	}{
		{name: "java", give: "4242 (java)" + rest, want: 3 * time.Second},
		{name: "a name with spaces and parens", give: "4242 (a) b (c))" + rest, want: 3 * time.Second},
		{name: "a name that ends the first byte", give: ")" + rest, want: 3 * time.Second},
		{name: "one field short of stime", give: "4242 (java) S 1 2 3 0 -1 4194304 100 0 0 0 250", wantErr: true},
		{name: "no CPU yet", give: "4242 (java) S 1 2 3 0 -1 4194304 100 0 0 0 0 0 0 0 20 0 30 0 12345 1000 200", want: 0},
		{name: "cut short", give: "4242 (java) S 1 2 3", wantErr: true},
		{name: "no name", give: "4242 java" + rest, wantErr: true},
		{name: "not a number", give: "4242 (java) S 1 2 3 0 -1 4194304 100 0 0 0 x 50 0 0", wantErr: true},
		{name: "a negative stime", give: "4242 (java) S 1 2 3 0 -1 4194304 100 0 0 0 250 -50 0 0", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCPUTime(tt.give)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("parseCPUTime = %s, %v; want %s, error %t", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestParseVmRSS(t *testing.T) {
	tests := []struct {
		name    string
		give    string
		want    int64
		wantErr bool
	}{
		{name: "typical", give: "Name:\tjava\nVmPeak:\t  9000 kB\nVmRSS:\t  1234 kB\nThreads:\t40\n", want: 1234 * 1024},
		{name: "no unit spacing", give: "VmRSS:\t1 kB\n", want: 1024},
		{name: "missing", give: "Name:\tjava\n", wantErr: true},
		{name: "not a number", give: "VmRSS:\tlots kB\n", wantErr: true},
		{name: "unexpected unit", give: "VmRSS:\t12 MB\n", wantErr: true},
		{name: "a line too long to scan", give: strings.Repeat("x", 100_000) + "\nVmRSS:\t1 kB\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseVmRSS(strings.NewReader(tt.give))
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseVmRSS() error = %v, wantErr %t", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("parseVmRSS() = %d, want %d", got, tt.want)
			}
		})
	}
}

// freePort returns a TCP port on loopback that nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestProcessServesOnItsPort(t *testing.T) {
	// The port the runner passes is the one the server listens on: a status
	// ping there counts its players.
	t.Setenv("FAKEMC_PLAYERS", "3")
	root, dir := newServerDir(t)
	spec := fakeSpec(dir)
	spec.Port = freePort(t)
	_, out := start(t, spec, root)
	out.waitFor(t, "Done (")
	players, err := mcproto.Ping(t.Context(), net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.Port)))
	if err != nil || players != (mcproto.Players{Online: 3, Max: 20}) {
		t.Errorf("Ping = %+v, %v; want 3 of 20", players, err)
	}
}
