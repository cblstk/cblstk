package node

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

const (
	// historySize is how much console output a server keeps for replay.
	historySize = 256 << 10
	// maxCommand is the longest console command accepted, in bytes.
	maxCommand = 1024
)

// Local is a node that runs servers on this machine. It implements
// nodeapi.API. Every state change happens under one lock, in the order the
// watchers see it.
type Local struct {
	runner runner.Runner

	mu       sync.Mutex
	servers  map[int64]*server
	watchers map[*watcher]struct{}
}

var _ nodeapi.API = (*Local)(nil)

// server is what the node knows about one server.
type server struct {
	id      int64
	state   nodeapi.State
	console *console
	inst    runner.Instance // nil while no process exists
}

// NewLocal returns a node that starts servers with r.
func NewLocal(r runner.Runner) *Local {
	return &Local{runner: r, servers: make(map[int64]*server), watchers: make(map[*watcher]struct{})}
}

// ListServers returns every server this node has run, by id.
func (n *Local) ListServers(_ context.Context) ([]nodeapi.Status, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	list := make([]nodeapi.Status, 0, len(n.servers))
	for _, srv := range n.servers {
		list = append(list, nodeapi.Status{ServerID: srv.id, State: srv.state})
	}
	slices.SortFunc(list, func(a, b nodeapi.Status) int { return cmp.Compare(a.ServerID, b.ServerID) })
	return list, nil
}

// StartServer starts s if it is stopped or crashed. A start the runner
// refuses leaves the server as it was.
func (n *Local) StartServer(ctx context.Context, s nodeapi.Server) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv := n.servers[s.ID]
	if srv == nil {
		srv = &server{id: s.ID, state: nodeapi.StateStopped, console: newConsole(historySize)}
	}
	if _, err := nodeapi.Transition(srv.state, nodeapi.EventStart); err != nil {
		return fmt.Errorf("start server %d: %w", s.ID, err)
	}
	inst, err := n.runner.Start(ctx, runner.Spec{
		Dir:        s.Dir,
		JavaPath:   s.JavaPath,
		JavaArgs:   s.JavaArgs,
		Jar:        s.Jar,
		MemLimitMB: s.MemLimitMB,
	})
	if err != nil {
		return fmt.Errorf("start server %d: %w", s.ID, err)
	}
	n.servers[s.ID] = srv
	srv.inst = inst
	srv.console.begin()
	n.fire(srv, nodeapi.EventStart, 0)
	go n.supervise(srv, inst)
	return nil
}

// supervise feeds the console and reports readiness until the process's
// output ends, then records its exit.
func (n *Local) supervise(srv *server, inst runner.Instance) {
	var ready readyDetector
	for chunk := range inst.Output() {
		srv.console.write(chunk)
		if ready.feed(chunk) {
			n.mu.Lock()
			n.fire(srv, nodeapi.EventReady, 0)
			n.mu.Unlock()
		}
	}
	code, err := inst.Wait()
	srv.console.end()
	ev := nodeapi.EventExitClean
	if err != nil || code != 0 {
		ev = nodeapi.EventExitError
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	srv.inst = nil
	n.fire(srv, ev, code)
}

// fire applies ev to srv and tells every watcher. An event the state does
// not allow, such as a Done line after a stop, is ignored. n.mu must be held.
func (n *Local) fire(srv *server, ev nodeapi.Event, exitCode int) bool {
	next, err := nodeapi.Transition(srv.state, ev)
	if err != nil {
		return false
	}
	change := nodeapi.StateEvent{ServerID: srv.id, From: srv.state, To: next, At: time.Now(), ExitCode: exitCode}
	srv.state = next
	for w := range n.watchers {
		w.push(change)
	}
	return true
}

// StopServer asks a starting or running server to stop and returns without
// waiting. Stopping a server that is already stopping does nothing.
func (n *Local) StopServer(_ context.Context, id int64) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, ok := n.servers[id]
	switch {
	case !ok:
		return fmt.Errorf("stop server %d: %w", id, nodeapi.ErrUnknownServer)
	case srv.state == nodeapi.StateStopping:
		return nil
	case !n.fire(srv, nodeapi.EventStop, 0):
		return fmt.Errorf("stop server %d: %w", id, nodeapi.ErrNotRunning)
	}
	// Stop escalates to SIGKILL, so it returns once the process is gone.
	go func(inst runner.Instance) { _ = inst.Stop(context.Background()) }(srv.inst)
	return nil
}

// SendCommand writes one console command to a server with a process. The
// command must be a single line of printable text, at most maxCommand bytes,
// so one call can never inject a second command.
func (n *Local) SendCommand(_ context.Context, id int64, cmd string) error {
	if err := checkCommand(cmd); err != nil {
		return fmt.Errorf("send command to server %d: %w", id, err)
	}
	inst, err := n.instance(id)
	if err != nil {
		return fmt.Errorf("send command to server %d: %w", id, err)
	}
	if err := inst.SendCommand(cmd); err != nil {
		return fmt.Errorf("send command to server %d: %w", id, err)
	}
	return nil
}

func checkCommand(cmd string) error {
	if cmd == "" || len(cmd) > maxCommand || !utf8.ValidString(cmd) || strings.ContainsFunc(cmd, unicode.IsControl) {
		return fmt.Errorf("%w: want one line of 1 to %d bytes of printable text", nodeapi.ErrInvalidCommand, maxCommand)
	}
	return nil
}

// StreamConsole returns the server's recent output and a channel of new
// output, which closes when ctx ends, the process exits or the reader falls
// behind.
func (n *Local) StreamConsole(ctx context.Context, id int64) (history []byte, live <-chan []byte, err error) {
	n.mu.Lock()
	srv, ok := n.servers[id]
	n.mu.Unlock()
	if !ok {
		return nil, nil, fmt.Errorf("stream console of server %d: %w", id, nodeapi.ErrUnknownServer)
	}
	history, live, cancel := srv.console.subscribe()
	context.AfterFunc(ctx, cancel)
	return history, live, nil
}

// Stats returns the resource usage of a server with a process.
func (n *Local) Stats(_ context.Context, id int64) (nodeapi.Stats, error) {
	inst, err := n.instance(id)
	if err != nil {
		return nodeapi.Stats{}, fmt.Errorf("stats of server %d: %w", id, err)
	}
	st, err := inst.Stats()
	if err != nil {
		return nodeapi.Stats{}, fmt.Errorf("stats of server %d: %w", id, err)
	}
	return nodeapi.Stats{RSSBytes: st.RSSBytes}, nil
}

// instance returns the process of server id.
func (n *Local) instance(id int64) (runner.Instance, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, ok := n.servers[id]
	if !ok {
		return nil, nodeapi.ErrUnknownServer
	}
	if srv.inst == nil {
		return nil, nodeapi.ErrNotRunning
	}
	return srv.inst, nil
}

// Watch returns every state change from now on, in order, until ctx ends.
// A watcher that reads slowly queues changes; it never holds the node up.
func (n *Local) Watch(ctx context.Context) <-chan nodeapi.StateEvent {
	w := newWatcher()
	n.mu.Lock()
	n.watchers[w] = struct{}{}
	n.mu.Unlock()
	go func() {
		w.run(ctx)
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.watchers, w)
	}()
	return w.out
}

// watcher queues state changes for one Watch caller. State changes are rare,
// so the queue stays short even when the caller lags.
type watcher struct {
	out  chan nodeapi.StateEvent
	wake chan struct{}

	mu    sync.Mutex
	queue []nodeapi.StateEvent
}

func newWatcher() *watcher {
	return &watcher{out: make(chan nodeapi.StateEvent), wake: make(chan struct{}, 1)}
}

// push queues ev without blocking.
func (w *watcher) push(ev nodeapi.StateEvent) {
	w.mu.Lock()
	w.queue = append(w.queue, ev)
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// run delivers queued changes until ctx ends, then closes out.
func (w *watcher) run(ctx context.Context) {
	defer close(w.out)
	for {
		w.mu.Lock()
		queued := w.queue
		w.queue = nil
		w.mu.Unlock()
		for _, ev := range queued {
			select {
			case w.out <- ev:
			case <-ctx.Done():
				return
			}
		}
		select {
		case <-w.wake:
		case <-ctx.Done():
			return
		}
	}
}
