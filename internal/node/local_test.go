package node

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/console"
	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

const doneLine = `[00:00:01] [Server thread/INFO]: Done (1.0s)! For help, type "help"` + "\n"

// fakeInstance is a server process driven by the test.
type fakeInstance struct {
	out      chan []byte
	done     chan struct{}
	stopped  chan struct{}
	exitOnce sync.Once
	stopOnce sync.Once
	code     int
	waitErr  error

	mu       sync.Mutex
	commands []string
	failWith error        // returned by SendCommand and Stats when set
	stats    runner.Stats // returned by Stats
}

func newFakeInstance() *fakeInstance {
	return &fakeInstance{out: make(chan []byte), done: make(chan struct{}), stopped: make(chan struct{}), stats: runner.Stats{RSSBytes: 42}}
}

// emit sends console output; it returns once the node has taken it.
func (f *fakeInstance) emit(s string) { f.out <- []byte(s) }

func (f *fakeInstance) exit(code int, err error) {
	f.exitOnce.Do(func() {
		f.code, f.waitErr = code, err
		close(f.out)
		close(f.done)
	})
}

func (f *fakeInstance) SendCommand(cmd string) error {
	select {
	case <-f.done:
		return runner.ErrExited
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	f.commands = append(f.commands, cmd)
	return nil
}

func (f *fakeInstance) Output() <-chan []byte { return f.out }

func (f *fakeInstance) Stop(ctx context.Context) error {
	f.stopOnce.Do(func() { close(f.stopped) })
	select {
	case <-f.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeInstance) Wait() (int, error) {
	<-f.done
	return f.code, f.waitErr
}

func (f *fakeInstance) Stats() (runner.Stats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return runner.Stats{}, f.failWith
	}
	return f.stats, nil
}

func (f *fakeInstance) setStats(st runner.Stats) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stats = st
}

func (f *fakeInstance) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failWith = err
}

type fakeRunner struct {
	mu    sync.Mutex
	err   error
	specs []runner.Spec
	insts []*fakeInstance

	// its worlds, in backup_test.go
	world    string        // what Pack writes
	packErr  error         // what Pack returns instead
	hold     chan struct{} // Pack, Restore and Remove wait for it to close, when set
	packs    []runner.Spec // what Pack was asked for
	begun    int           // how many Restores have begun
	restores []runner.Spec // what Restore was asked for
	restored string        // what Restore read last
	removes  []runner.Spec // what Remove was asked for

	// in files_test.go
	requests []world.Request // what File was asked for
	written  string          // what File wrote last
	real     runner.Files    // does what File is asked, when set
}

func (r *fakeRunner) Start(_ context.Context, s runner.Spec) (runner.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	inst := newFakeInstance()
	r.specs = append(r.specs, s)
	r.insts = append(r.insts, inst)
	return inst, nil
}

func (r *fakeRunner) setErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *fakeRunner) last() *fakeInstance {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.insts[len(r.insts)-1]
}

// newTestNode returns a node on a fake runner and a watch on its events.
// Cleanup ends every fake process so no supervisor outlives the test.
func newTestNode(t *testing.T) (*Local, *fakeRunner, <-chan nodeapi.StateEvent) {
	t.Helper()
	return newTestNodeWith(t, config{numCPU: 1, ping: noPing})
}

// noPing is a ping that never reaches a server.
func noPing(context.Context, string) (mcproto.Players, error) {
	return mcproto.Players{}, errors.New("no server")
}

// newTestNodeWith is newTestNode with cfg, which samples only when the
// test says unless it sets sampleEvery, and keeps its backups in a new
// directory unless it sets one.
func newTestNodeWith(t *testing.T, cfg config) (*Local, *fakeRunner, <-chan nodeapi.StateEvent) {
	t.Helper()
	r := &fakeRunner{}
	if cfg.backups == "" {
		cfg.backups = t.TempDir()
	}
	n, err := open(context.Background(), r, cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, inst := range r.insts {
			inst.exit(0, nil)
		}
	})
	return n, r, n.Watch(ctx)
}

func testServer(id int64) nodeapi.Server {
	return nodeapi.Server{
		ID: id, Dir: "/srv/mc", Jar: "server.jar", ArgsFile: "libraries/unix_args.txt", JavaPath: "java",
		JavaArgs: []string{"-XX:+UseG1GC"}, MemLimitMB: 1024, Port: 25565,
	}
}

func nextEvent(t *testing.T, events <-chan nodeapi.StateEvent) nodeapi.StateEvent {
	t.Helper()
	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("watch channel closed")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no state event within 5s")
	}
	return nodeapi.StateEvent{}
}

func wantEvent(t *testing.T, events <-chan nodeapi.StateEvent, id int64, from, to nodeapi.State) nodeapi.StateEvent {
	t.Helper()
	ev := nextEvent(t, events)
	if ev.ServerID != id || ev.From != from || ev.To != to || ev.At.IsZero() {
		t.Fatalf("event = %+v, want server %d %s -> %s with a time", ev, id, from, to)
	}
	if (to.Active() || !from.Active()) && ev.ExitCode != 0 {
		t.Fatalf("event %s -> %s has exit code %d, want 0: no process exited", from, to, ev.ExitCode)
	}
	return ev
}

func wantState(t *testing.T, n *Local, id int64, want nodeapi.State) {
	t.Helper()
	list, err := n.ListServers(context.Background())
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	for _, s := range list {
		if s.ServerID == id {
			if s.State != want {
				t.Fatalf("server %d is %s, want %s", id, s.State, want)
			}
			return
		}
	}
	t.Fatalf("server %d not listed, want %s", id, want)
}

// startRunning starts server id and brings it to running.
func startRunning(t *testing.T, n *Local, r *fakeRunner, events <-chan nodeapi.StateEvent, id int64) *fakeInstance {
	t.Helper()
	if err := n.StartServer(context.Background(), testServer(id)); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	wantEvent(t, events, id, nodeapi.StateStopped, nodeapi.StateStarting)
	inst := r.last()
	inst.emit(doneLine)
	wantEvent(t, events, id, nodeapi.StateStarting, nodeapi.StateRunning)
	return inst
}

func TestLocalLifecycle(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := context.Background()

	if err := n.StartServer(ctx, testServer(7)); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	wantEvent(t, events, 7, nodeapi.StateStopped, nodeapi.StateStarting)
	wantState(t, n, 7, nodeapi.StateStarting)
	want := runner.Spec{ID: 7, Dir: "/srv/mc", JavaPath: "java", JavaArgs: []string{"-XX:+UseG1GC"}, Jar: "server.jar", ArgsFile: "libraries/unix_args.txt", MemLimitMB: 1024, Port: 25565}
	if !reflect.DeepEqual(r.specs[0], want) {
		t.Errorf("runner spec = %+v, want %+v", r.specs[0], want)
	}

	inst := r.last()
	inst.emit(doneLine[:30]) // the Done line split across chunks
	inst.emit(doneLine[30:])
	wantEvent(t, events, 7, nodeapi.StateStarting, nodeapi.StateRunning)
	inst.emit(doneLine) // a second Done line changes nothing

	stats, err := n.Stats(ctx, 7)
	if err != nil || stats.RSSBytes != 42 {
		t.Errorf("Stats = %+v, %v; want RSS 42", stats, err)
	}

	if err := n.StopServer(ctx, 7); err != nil {
		t.Fatalf("StopServer: %v", err)
	}
	wantEvent(t, events, 7, nodeapi.StateRunning, nodeapi.StateStopping)
	<-inst.stopped
	if err := n.StopServer(ctx, 7); err != nil {
		t.Errorf("second StopServer while stopping: %v, want nil", err)
	}

	inst.exit(0, nil)
	ev := wantEvent(t, events, 7, nodeapi.StateStopping, nodeapi.StateStopped)
	if ev.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", ev.ExitCode)
	}
	wantState(t, n, 7, nodeapi.StateStopped)
}

func TestLocalExit(t *testing.T) {
	errWait := errors.New("wait failed")
	tests := []struct {
		name     string
		giveDone bool // reach running before the exit
		giveStop bool // request a stop before the exit
		giveCode int
		giveErr  error
		want     nodeapi.State
	}{
		{name: "clean exit while starting", giveCode: 0, want: nodeapi.StateStopped},
		{name: "error exit while starting", giveCode: 1, want: nodeapi.StateCrashed},
		{name: "clean exit while running", giveDone: true, giveCode: 0, want: nodeapi.StateStopped},
		{name: "crash while running", giveDone: true, giveCode: 3, want: nodeapi.StateCrashed},
		{name: "wait error while running", giveDone: true, giveCode: 0, giveErr: errWait, want: nodeapi.StateCrashed},
		{name: "killed after a stop", giveDone: true, giveStop: true, giveCode: -1, want: nodeapi.StateStopped},
		{name: "stop while starting", giveStop: true, giveCode: 0, want: nodeapi.StateStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, r, events := newTestNode(t)
			ctx := context.Background()
			if err := n.StartServer(ctx, testServer(1)); err != nil {
				t.Fatalf("StartServer: %v", err)
			}
			from := wantEvent(t, events, 1, nodeapi.StateStopped, nodeapi.StateStarting).To
			inst := r.last()
			if tt.giveDone {
				inst.emit(doneLine)
				from = wantEvent(t, events, 1, nodeapi.StateStarting, nodeapi.StateRunning).To
			}
			if tt.giveStop {
				if err := n.StopServer(ctx, 1); err != nil {
					t.Fatalf("StopServer: %v", err)
				}
				from = wantEvent(t, events, 1, from, nodeapi.StateStopping).To
				inst.emit(doneLine) // a Done line after a stop is ignored
			}

			inst.exit(tt.giveCode, tt.giveErr)
			ev := wantEvent(t, events, 1, from, tt.want)
			if ev.ExitCode != tt.giveCode {
				t.Errorf("exit code = %d, want %d", ev.ExitCode, tt.giveCode)
			}
			wantState(t, n, 1, tt.want)
			if _, err := n.Stats(ctx, 1); !errors.Is(err, nodeapi.ErrNotRunning) {
				t.Errorf("Stats after exit: %v, want ErrNotRunning", err)
			}
			if err := n.SendCommand(ctx, 1, "list"); !errors.Is(err, nodeapi.ErrNotRunning) {
				t.Errorf("SendCommand after exit: %v, want ErrNotRunning", err)
			}
			if err := n.StopServer(ctx, 1); !errors.Is(err, nodeapi.ErrNotRunning) {
				t.Errorf("StopServer after exit: %v, want ErrNotRunning", err)
			}
		})
	}
}

func TestLocalStartErrors(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := context.Background()

	errBoom := errors.New("boom")
	r.setErr(errBoom)
	if err := n.StartServer(ctx, testServer(1)); !errors.Is(err, errBoom) {
		t.Fatalf("StartServer with a failing runner: %v, want boom", err)
	}
	if list, _ := n.ListServers(ctx); len(list) != 0 {
		t.Errorf("a failed start listed %v, want nothing", list)
	}

	r.setErr(nil)
	startRunning(t, n, r, events, 1) // its first event proves the failure sent none
	if err := n.StartServer(ctx, testServer(1)); !errors.Is(err, nodeapi.ErrInvalidTransition) {
		t.Errorf("StartServer while running: %v, want ErrInvalidTransition", err)
	}

	r.last().exit(3, nil)
	wantEvent(t, events, 1, nodeapi.StateRunning, nodeapi.StateCrashed)
	r.setErr(errBoom)
	if err := n.StartServer(ctx, testServer(1)); !errors.Is(err, errBoom) {
		t.Fatalf("restart with a failing runner: %v, want boom", err)
	}
	wantState(t, n, 1, nodeapi.StateCrashed)
}

func TestLocalUnknownServer(t *testing.T) {
	n, _, _ := newTestNode(t)
	ctx := context.Background()
	calls := map[string]func() error{
		"StopServer":  func() error { return n.StopServer(ctx, 9) },
		"SendCommand": func() error { return n.SendCommand(ctx, 9, "list") },
		"Stats":       func() error { _, err := n.Stats(ctx, 9); return err },
		"StreamConsole": func() error {
			_, _, err := n.StreamConsole(ctx, 9)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, nodeapi.ErrUnknownServer) {
				t.Errorf("%s on an unknown server: %v, want ErrUnknownServer", name, err)
			}
		})
	}
}

func TestLocalInstanceErrors(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := context.Background()
	inst := startRunning(t, n, r, events, 1)
	errBroken := errors.New("broken pipe")
	inst.fail(errBroken)
	if err := n.SendCommand(ctx, 1, "list"); !errors.Is(err, errBroken) {
		t.Errorf("SendCommand: %v, want the instance's error", err)
	}
	if _, err := n.Stats(ctx, 1); !errors.Is(err, errBroken) {
		t.Errorf("Stats: %v, want the instance's error", err)
	}
}

func TestLocalSendCommand(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := context.Background()
	inst := startRunning(t, n, r, events, 1)

	invalid := []struct {
		name string
		give string
	}{
		{name: "empty", give: ""},
		{name: "newline", give: "say a\nop steve"},
		{name: "trailing newline", give: "list\n"},
		{name: "carriage return", give: "say a\rop steve"},
		{name: "escape sequence", give: "say \x1b[31mred"},
		{name: "nul", give: "say \x00"},
		{name: "delete", give: "say \x7f"},
		{name: "C1 next line", give: "say a\u0085op steve"},
		{name: "invalid utf-8", give: "say \xff"},
		{name: "over 1 KiB", give: strings.Repeat("a", console.MaxCommand+1)},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			if err := n.SendCommand(ctx, 1, tt.give); !errors.Is(err, nodeapi.ErrInvalidCommand) {
				t.Errorf("SendCommand(%q) = %v, want ErrInvalidCommand", tt.give, err)
			}
		})
	}

	valid := []string{"say hi", "say héllo wörld", strings.Repeat("a", console.MaxCommand)}
	for _, cmd := range valid {
		if err := n.SendCommand(ctx, 1, cmd); err != nil {
			t.Errorf("SendCommand(%.20q): %v", cmd, err)
		}
	}
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if !reflect.DeepEqual(inst.commands, valid) {
		t.Errorf("server received %.60q, want only the valid commands", inst.commands)
	}
}

// startWithOutput starts server id with output before its Done line. The
// running event fires after the Done chunk is written, so it orders the
// output before anything the test does next.
func startWithOutput(t *testing.T, n *Local, r *fakeRunner, events <-chan nodeapi.StateEvent, from nodeapi.State, output string) *fakeInstance {
	t.Helper()
	if err := n.StartServer(context.Background(), testServer(1)); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	wantEvent(t, events, 1, from, nodeapi.StateStarting)
	inst := r.last()
	inst.emit(output)
	inst.emit(doneLine)
	wantEvent(t, events, 1, nodeapi.StateStarting, nodeapi.StateRunning)
	return inst
}

func TestLocalStreamConsole(t *testing.T) {
	n, r, events := newTestNode(t)
	inst := startWithOutput(t, n, r, events, nodeapi.StateStopped, "hello\n")

	ctx, cancel := context.WithCancel(context.Background())
	history, live, err := n.StreamConsole(ctx, 1)
	if err != nil {
		t.Fatalf("StreamConsole: %v", err)
	}
	if want := "hello\n" + doneLine; string(history) != want {
		t.Errorf("history = %q, want %q", history, want)
	}
	inst.emit("live\n")
	if got := <-live; string(got) != "live\n" {
		t.Errorf("live = %q, want %q", got, "live\n")
	}
	cancel()
	waitClosed(t, live, "after the stream's context ended")

	_, live, err = n.StreamConsole(context.Background(), 1)
	if err != nil {
		t.Fatalf("StreamConsole: %v", err)
	}
	inst.exit(3, nil)
	waitClosed(t, live, "after the server exited")
	wantEvent(t, events, 1, nodeapi.StateRunning, nodeapi.StateCrashed)

	// A restart keeps the history and streams the new run live.
	inst = startWithOutput(t, n, r, events, nodeapi.StateCrashed, "restart\n")
	history, live, err = n.StreamConsole(context.Background(), 1)
	if err != nil {
		t.Fatalf("StreamConsole after restart: %v", err)
	}
	if want := "hello\n" + doneLine + "live\nrestart\n" + doneLine; string(history) != want {
		t.Errorf("history after restart = %q, want the first run kept", history)
	}
	inst.emit("second run\n")
	if got := <-live; string(got) != "second run\n" {
		t.Errorf("live after restart = %q, want %q", got, "second run\n")
	}
}

func waitClosed(t *testing.T, ch <-chan []byte, when string) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatalf("live channel still open %s", when)
		}
	}
}

func TestLocalListServersSorted(t *testing.T) {
	n, r, events := newTestNode(t)
	for _, id := range []int64{3, 1, 2} {
		startRunning(t, n, r, events, id)
	}
	list, err := n.ListServers(context.Background())
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	var ids []int64
	for _, s := range list {
		ids = append(ids, s.ServerID)
	}
	if !reflect.DeepEqual(ids, []int64{1, 2, 3}) {
		t.Errorf("ListServers ids = %v, want [1 2 3]", ids)
	}
}

func TestLocalWatch(t *testing.T) {
	n, r, events := newTestNode(t)

	// A watcher nobody reads must not hold the node up.
	unreadCtx, cancelUnread := context.WithCancel(context.Background())
	unread := n.Watch(unreadCtx)

	ctx, cancel := context.WithCancel(context.Background())
	second := n.Watch(ctx)

	startRunning(t, n, r, events, 1) // two events; the unread watcher queues them
	for _, want := range []nodeapi.State{nodeapi.StateStarting, nodeapi.StateRunning} {
		if ev := nextEvent(t, second); ev.To != want {
			t.Errorf("second watcher got %s, want %s", ev.To, want)
		}
	}

	cancel()
	select {
	case _, ok := <-second:
		if ok {
			t.Error("cancelled watcher received an event")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled watcher's channel did not close")
	}

	// Cancelling a watcher with changes still queued closes it too.
	cancelUnread()
	timeout := time.After(5 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-unread:
		case <-timeout:
			t.Fatal("cancelled unread watcher's channel did not close")
		}
	}
	if err := n.StopServer(context.Background(), 1); err != nil {
		t.Fatalf("StopServer: %v", err)
	}
	wantEvent(t, events, 1, nodeapi.StateRunning, nodeapi.StateStopping)
}

func TestLocalShutdown(t *testing.T) {
	n, r, events := newTestNode(t)
	ctx := context.Background()
	running := startRunning(t, n, r, events, 1)
	if err := n.StartServer(ctx, testServer(2)); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	wantEvent(t, events, 2, nodeapi.StateStopped, nodeapi.StateStarting)
	starting := r.last()

	result := make(chan error, 1)
	go func() { result <- n.Shutdown(ctx) }()

	// Both servers are asked to stop, in either order.
	got := map[int64]nodeapi.State{}
	for range 2 {
		ev := nextEvent(t, events)
		got[ev.ServerID] = ev.From
		if ev.To != nodeapi.StateStopping || ev.ExitCode != 0 {
			t.Errorf("shutdown moved server %d to %s with exit code %d, want stopping and 0", ev.ServerID, ev.To, ev.ExitCode)
		}
	}
	if got[1] != nodeapi.StateRunning || got[2] != nodeapi.StateStarting {
		t.Errorf("stopped from %v, want 1 from running and 2 from starting", got)
	}
	<-running.stopped
	<-starting.stopped
	select {
	case err := <-result:
		t.Fatalf("Shutdown returned %v before the servers exited", err)
	default:
	}

	running.exit(0, nil)
	starting.exit(-1, nil)
	for range 2 {
		if ev := nextEvent(t, events); ev.To != nodeapi.StateStopped {
			t.Errorf("server %d ended %s, want stopped", ev.ServerID, ev.To)
		}
	}
	if err := <-result; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	// Every change was delivered, then the watch closed.
	if ev, open := <-events; open {
		t.Errorf("watch still open after shutdown, got %+v", ev)
	}
	if _, open := <-n.Watch(ctx); open {
		t.Error("a watch after shutdown is open")
	}
	if err := n.StartServer(ctx, testServer(1)); !errors.Is(err, ErrClosed) {
		t.Errorf("StartServer after shutdown: %v, want ErrClosed", err)
	}
}

func TestLocalShutdownTimesOut(t *testing.T) {
	n, r, events := newTestNode(t)
	inst := startRunning(t, n, r, events, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := n.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown with a server that never exits: %v, want DeadlineExceeded", err)
	}
	<-inst.stopped
	// The watch still closes, so the panel is never left waiting.
	timeout := time.After(5 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-events:
		case <-timeout:
			t.Fatal("watch did not close after a timed-out shutdown")
		}
	}
}

func TestLocalShutdownIdle(t *testing.T) {
	n, _, events := newTestNode(t)
	if err := n.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown with nothing running: %v", err)
	}
	if _, open := <-events; open {
		t.Error("watch open after shutdown")
	}
}
