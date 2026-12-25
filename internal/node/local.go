package node

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/console"
	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// ErrClosed means the node has shut down and starts nothing.
var ErrClosed = errors.New("node is shut down")

// Local is a node that runs servers on this machine. It implements
// nodeapi.API. Every state change happens under one lock, in the order the
// watchers see it.
type Local struct {
	runner      runner.Runner
	cfg         config
	supervisors sync.WaitGroup // and the sampler
	tasks       sync.WaitGroup // backups, restores, installs and file requests
	// background is the sampler's and the tasks' context, which Shutdown
	// ends with stopBackground.
	background     context.Context
	stopBackground context.CancelFunc

	mu       sync.Mutex
	closed   bool
	servers  map[int64]*server
	files    map[int64]*fileUse // the file request each server serves, if any
	watchers map[*watcher]struct{}
}

var _ nodeapi.API = (*Local)(nil)

// config is how a node samples its servers, keeps their backups and installs
// them. Tests set their own.
type config struct {
	sampleEvery time.Duration // 0: only when the test calls sample
	ping        pingFunc
	numCPU      int
	listen      listenFunc // binds a sleeping server's port

	backups     string // the directory of every server's backups
	backupMax   int64  // bytes one backup may take; 0: DefaultBackupMaxMB
	minFree     uint64 // bytes a backup leaves free on its filesystem
	free        func(dir string) (uint64, error)
	saveTimeout time.Duration // 0: saveTimeout

	servers        string            // the directory every server's directory is in
	installMax     int64             // bytes one jar may take; 0: installMaxBytes
	packMax        int64             // bytes a modpack's files may take together; 0: nodeapi.MaxPackSize
	installTimeout time.Duration     // 0: installTimeout
	transport      http.RoundTripper // what downloads go through; nil: http.DefaultTransport

	log *slog.Logger
}

// Options are how Open sets up a node.
type Options struct {
	// Servers is the directory every server's directory is in: a server is
	// installed nowhere else.
	Servers string
	// Backups is the directory each server's backups go in, by ID. Open
	// makes it, mode 0700.
	Backups string
	// BackupMaxMB caps one backup; 0 means DefaultBackupMaxMB.
	BackupMaxMB int
	// Log gets what fails in the background, such as a backup; nil means
	// slog's default logger.
	Log *slog.Logger
}

// server is what the node knows about one server.
type server struct {
	id      int64
	state   nodeapi.State
	console *console.Buffer
	inst    runner.Instance // nil while no process exists
	spec    nodeapi.Server  // the latest the panel handed over; no port in a server taken back
	history history         // the samples of inst's run

	emptySince     time.Time    // since when inst's run has had nobody on; zero while someone plays
	sleepAfterExit bool         // inst is stopping to sleep
	sleeper        net.Listener // the port it holds while it sleeps

	task nodeapi.Task     // what it does to the server's files, if anything
	last nodeapi.LastTask // how its last task ended
}

// Open returns a node that starts servers with r. When r's servers outlive
// the node (runner.Persistent), it takes back the ones still running: each
// comes back starting, and its console's history, which holds the Done line
// of a server that is up, moves it to running.
//
// Every 10 s the node samples each server with a process: its memory, its
// CPU share of the whole machine, and its players, by a status ping to
// 127.0.0.1 on its port. A server with nobody on for its SleepAfter is put
// to sleep.
//
// When the runner can pack and restore worlds (runner.Worlds), the node
// keeps each server's backups in opts.Backups.
func Open(ctx context.Context, r runner.Runner, opts Options) (*Local, error) {
	if opts.Backups == "" {
		return nil, errors.New("open node: no backups directory")
	}
	if opts.Servers == "" {
		return nil, errors.New("open node: no servers directory")
	}
	return open(ctx, r, config{
		sampleEvery: sampleEvery,
		ping:        mcproto.Ping,
		numCPU:      runtime.NumCPU(),
		listen:      listenTCP,
		backups:     opts.Backups,
		backupMax:   int64(opts.BackupMaxMB) << 20,
		minFree:     minFreeBytes,
		servers:     opts.Servers,
		log:         opts.Log,
	})
}

func open(ctx context.Context, r runner.Runner, cfg config) (*Local, error) {
	cfg.backupMax = cmp.Or(cfg.backupMax, DefaultBackupMaxMB<<20)
	cfg.saveTimeout = cmp.Or(cfg.saveTimeout, saveTimeout)
	cfg.installMax = cmp.Or(cfg.installMax, installMaxBytes)
	cfg.packMax = cmp.Or(cfg.packMax, nodeapi.MaxPackSize)
	cfg.installTimeout = cmp.Or(cfg.installTimeout, installTimeout)
	if cfg.free == nil {
		cfg.free = freeSpace
	}
	if cfg.listen == nil {
		cfg.listen = listenTCP
	}
	if cfg.log == nil {
		cfg.log = slog.Default()
	}
	if err := prepareBackups(cfg.backups); err != nil {
		return nil, fmt.Errorf("open node: %w", err)
	}
	n := &Local{
		runner: r, cfg: cfg, servers: make(map[int64]*server), files: make(map[int64]*fileUse),
		watchers: make(map[*watcher]struct{}),
	}
	if err := n.adopt(ctx); err != nil {
		return nil, err
	}
	n.background, n.stopBackground = context.WithCancel(context.Background())
	if cfg.sampleEvery > 0 {
		n.supervisors.Go(func() { n.sampleLoop(n.background, cfg.sampleEvery) })
	}
	return n, nil
}

// adopt takes back the servers of a persistent runner that still run.
func (n *Local) adopt(ctx context.Context) error {
	p, ok := n.runner.(runner.Persistent)
	if !ok {
		return nil
	}
	adopted, err := p.Running(ctx)
	if err != nil {
		return fmt.Errorf("open node: %w", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, a := range adopted {
		srv := n.server(a.ID)
		n.servers[a.ID] = srv
		n.run(srv, a.Inst)
	}
	return nil
}

// ListServers returns every server this node has run, by id.
func (n *Local) ListServers(_ context.Context) ([]nodeapi.Status, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	list := make([]nodeapi.Status, 0, len(n.servers))
	for _, srv := range n.servers {
		list = append(list, nodeapi.Status{ServerID: srv.id, State: srv.state, Task: srv.task})
	}
	slices.SortFunc(list, func(a, b nodeapi.Status) int { return cmp.Compare(a.ServerID, b.ServerID) })
	return list, nil
}

// StartServer starts s if it is stopped, crashed or sleeping, has no task
// and none of its files is being changed. A sleeping server lets its port go first, for the server to bind. A
// start the runner refuses leaves the server as it was.
func (n *Local) StartServer(ctx context.Context, s nodeapi.Server) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.start(ctx, s); err != nil {
		return fmt.Errorf("start server %d: %w", s.ID, err)
	}
	return nil
}

// start is StartServer, with n.mu held.
func (n *Local) start(ctx context.Context, s nodeapi.Server) error {
	if n.closed {
		return ErrClosed
	}
	srv := n.server(s.ID)
	if use := n.files[s.ID]; srv.task != nodeapi.TaskNone || use != nil && use.change {
		return nodeapi.ErrBusy
	}
	if _, err := nodeapi.Transition(srv.state, nodeapi.EventStart); err != nil {
		return err
	}
	n.letGo(srv)
	inst, err := n.runner.Start(ctx, runnerSpec(s))
	if err != nil {
		n.backToSleep(srv)
		return err
	}
	n.servers[s.ID] = srv
	srv.spec = s
	n.run(srv, inst)
	return nil
}

// server returns server id, which is new and stopped if the node never ran
// it. n.mu must be held; the caller adds a new one to n.servers.
func (n *Local) server(id int64) *server {
	if srv := n.servers[id]; srv != nil {
		return srv
	}
	return &server{id: id, state: nodeapi.StateStopped, console: console.NewBuffer(console.HistorySize), spec: nodeapi.Server{ID: id}}
}

// runnerSpec is what the runner needs of s.
func runnerSpec(s nodeapi.Server) runner.Spec {
	return runner.Spec{
		ID:         s.ID,
		Dir:        s.Dir,
		JavaPath:   s.JavaPath,
		JavaArgs:   s.JavaArgs,
		Jar:        s.Jar,
		ArgsFile:   s.ArgsFile,
		MemLimitMB: s.MemLimitMB,
		Port:       s.Port,
	}
}

// run makes inst srv's process, moves srv to starting and supervises it.
// n.mu must be held.
func (n *Local) run(srv *server, inst runner.Instance) {
	srv.inst = inst
	srv.history = history{}
	srv.emptySince = time.Time{}
	srv.console.Begin()
	n.fire(srv, nodeapi.EventStart, 0)
	n.supervisors.Go(func() { n.supervise(srv, inst) })
}

// supervise feeds the console and reports readiness until the process's
// output ends, then records its exit. A server the node let go of keeps its
// state: it still runs, without the node.
func (n *Local) supervise(srv *server, inst runner.Instance) {
	ready := lineDetector{pattern: donePattern}
	for chunk := range inst.Output() {
		srv.console.Append(chunk)
		if ready.feed(chunk) {
			n.mu.Lock()
			n.fire(srv, nodeapi.EventReady, 0)
			n.mu.Unlock()
		}
	}
	code, err := inst.Wait()
	srv.console.End()
	if err != nil {
		n.cfg.log.Warn("server ended with an error", "server", srv.id, "err", err)
	}
	ev := nodeapi.EventExitClean
	if err != nil || code != 0 {
		ev = nodeapi.EventExitError
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	srv.inst = nil
	if errors.Is(err, runner.ErrDetached) {
		return
	}
	n.fire(srv, ev, code)
	if srv.sleepAfterExit {
		srv.sleepAfterExit = false
		n.sleepAfterStop(srv)
	}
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
// waiting. Stopping a server that is already stopping does nothing, but
// one stopping to sleep stays stopped. A sleeping server stops at once and
// lets its port go. A server being backed up is not stopped: it would
// write its world while the backup reads it.
func (n *Local) StopServer(_ context.Context, id int64) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, ok := n.servers[id]
	switch {
	case !ok:
		return fmt.Errorf("stop server %d: %w", id, nodeapi.ErrUnknownServer)
	case srv.state == nodeapi.StateStopping:
		srv.sleepAfterExit = false
		return nil
	case srv.state == nodeapi.StateSleeping:
		n.letGo(srv)
		n.fire(srv, nodeapi.EventStop, 0)
		return nil
	case srv.task != nodeapi.TaskNone:
		return fmt.Errorf("stop server %d: %w", id, nodeapi.ErrBusy)
	case !n.fire(srv, nodeapi.EventStop, 0):
		return fmt.Errorf("stop server %d: %w", id, nodeapi.ErrNotRunning)
	}
	stopInBackground(srv.inst)
	return nil
}

// stopInBackground stops inst without waiting. Stop escalates to SIGKILL,
// so the goroutine ends once the process is gone.
func stopInBackground(inst runner.Instance) {
	go func() { _ = inst.Stop(context.Background()) }()
}

// Shutdown ends every backup, restore and install, then lets go of every server
// that outlives the node (runner.Detacher) and stops the others. A
// sleeping server lets its port go and stays sleeping. It waits
// until they have exited and their last state changes are queued, or until
// ctx ends. Then it closes every watch channel once what was queued has
// been delivered. The node starts nothing afterwards.
func (n *Local) Shutdown(ctx context.Context) error {
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
	// A live backup sends save-on as it ends, while the server still runs.
	n.stopBackground()
	tasksErr := waitGroup(ctx, &n.tasks)

	n.mu.Lock()
	for _, srv := range n.servers {
		if srv.state == nodeapi.StateSleeping {
			n.letGo(srv)
			continue
		}
		if d, ok := srv.inst.(runner.Detacher); ok && d.Detach() == nil {
			continue
		}
		if n.fire(srv, nodeapi.EventStop, 0) {
			stopInBackground(srv.inst)
		}
	}
	n.mu.Unlock()

	err := cmp.Or(tasksErr, waitGroup(ctx, &n.supervisors))

	n.mu.Lock()
	defer n.mu.Unlock()
	for w := range n.watchers {
		w.close()
	}
	return err
}

// waitGroup waits for wg, or until ctx ends.
func waitGroup(ctx context.Context, wg *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("shut down node: %w", ctx.Err())
	}
}

// SendCommand writes one console command to a server with a process. The
// command must be a single line of printable text, at most console.MaxCommand bytes,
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
	if !console.ValidCommand(cmd) {
		return fmt.Errorf("%w: want one line of 1 to %d bytes of printable text", nodeapi.ErrInvalidCommand, console.MaxCommand)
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
	history, live, cancel := srv.console.Subscribe()
	context.AfterFunc(ctx, cancel)
	return history, live, nil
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
	if n.closed {
		w.close()
	}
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
	out       chan nodeapi.StateEvent
	wake      chan struct{}
	closing   chan struct{}
	closeOnce sync.Once

	mu    sync.Mutex
	queue []nodeapi.StateEvent
}

func newWatcher() *watcher {
	return &watcher{
		out:     make(chan nodeapi.StateEvent),
		wake:    make(chan struct{}, 1),
		closing: make(chan struct{}),
	}
}

// close makes run deliver what is queued and then close out.
func (w *watcher) close() {
	w.closeOnce.Do(func() { close(w.closing) })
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

// run delivers queued changes until ctx ends or the watcher is closed,
// then closes out.
func (w *watcher) run(ctx context.Context) {
	defer close(w.out)
	for {
		w.deliver(ctx)
		select {
		case <-w.wake:
		case <-w.closing:
			w.deliver(ctx)
			return
		case <-ctx.Done():
			return
		}
	}
}

// deliver sends everything queued so far, giving up when ctx ends.
func (w *watcher) deliver(ctx context.Context) {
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
}
