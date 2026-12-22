package systemd

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/unixsock"
)

const (
	// defaultPoll is how often an instance reads its unit's state while it
	// waits for the console or for the end.
	defaultPoll = 250 * time.Millisecond
	// maxShowFailures is how many systemctl show calls in a row may fail
	// before an instance gives up waiting for its unit to end.
	maxShowFailures = 10
)

// Runner runs each server as its unit, cblstk-server@<id>.service: the node
// side of the systemd runner. Servers outlive cblstk, and Running finds them
// again.
type Runner struct {
	Mode    Mode
	Runtime string // the manager's runtime directory: /run, or $XDG_RUNTIME_DIR for ModeUser
	Cgroup  string // where cgroup2 is mounted; empty means /sys/fs/cgroup
	Log     *slog.Logger

	// Systemctl runs systemctl with args and returns its output; nil runs
	// the real one. For tests.
	Systemctl func(ctx context.Context, args ...string) (string, error)
	// PollInterval overrides defaultPoll when it is not zero, for tests.
	PollInterval time.Duration
}

var _ runner.Persistent = (*Runner)(nil)

// Start sets the unit's memory limit and returns. The instance then starts
// the unit, hands its supervisor the spec and the template, and connects to
// its console in the background, so a slow start never holds up the node: a
// start that fails shows as an exit, with its cause in Wait's error.
func (r *Runner) Start(ctx context.Context, s runner.Spec) (runner.Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkSpec(s); err != nil {
		return nil, err
	}
	unit := UnitName(s.ID)
	limit := fmt.Sprintf("MemoryMax=%dM", runner.CgroupLimitMB(s.MemLimitMB))
	if _, err := r.systemctl(ctx, "set-property", "--runtime", unit, limit, "MemorySwapMax=0"); err != nil {
		return nil, fmt.Errorf("start server %d: %w", s.ID, err)
	}
	// A unit that never failed has nothing to reset, which is no reason
	// not to start it.
	if _, err := r.systemctl(ctx, "reset-failed", unit); err != nil {
		r.log().Debug("reset-failed", "unit", unit, "err", err)
	}
	return r.newInstance(s.ID, &s), nil
}

// Running returns an instance for every server unit that is running.
func (r *Runner) Running(ctx context.Context) ([]runner.Adopted, error) {
	out, err := r.systemctl(ctx, "list-units", "--all", "--plain", "--no-legend", "--full", "-o", "json", unitPrefix+"*"+unitSuffix)
	if err != nil {
		return nil, fmt.Errorf("find running servers: %w", err)
	}
	units, err := parseUnitList(out)
	if err != nil {
		return nil, fmt.Errorf("find running servers: %w", err)
	}
	var adopted []runner.Adopted
	for _, u := range units {
		id, ok := unitID(u.Unit)
		if !ok || u.Active != "active" {
			continue
		}
		adopted = append(adopted, runner.Adopted{ID: id, Inst: r.newInstance(id, nil)})
	}
	return adopted, nil
}

func checkSpec(s runner.Spec) error {
	switch {
	case s.ID < 1:
		return fmt.Errorf("%w: server ID %d", runner.ErrInvalidSpec, s.ID)
	case s.MemLimitMB < 1:
		return fmt.Errorf("%w: memory limit %d MB", runner.ErrInvalidSpec, s.MemLimitMB)
	case s.JavaPath == "":
		return fmt.Errorf("%w: no java path", runner.ErrInvalidSpec)
	}
	if err := runner.CheckPort(s.Port); err != nil {
		return err
	}
	if err := runner.CheckArgsFile(s.ArgsFile); err != nil {
		return err
	}
	return runner.CheckJar(s.Dir, s.Jar)
}

func (r *Runner) log() *slog.Logger { return orDefault(r.Log) }

// orDefault is log, or slog's default logger if log is nil.
func orDefault(log *slog.Logger) *slog.Logger { return cmp.Or(log, slog.Default()) }

func (r *Runner) poll() time.Duration { return cmp.Or(r.PollInterval, defaultPoll) }

// instance is one server's unit, seen from the node through its console
// socket.
type instance struct {
	r         *Runner
	id        int64
	unit      string
	socket    string // console.sock
	provision string // provision.sock

	out         chan []byte
	runner.Exit // once the unit has ended, or the instance detached

	detach     chan struct{}
	detachOnce sync.Once
	stopOnce   sync.Once

	mu   sync.Mutex
	conn net.Conn // the console connection, nil between connections

	groupMu sync.Mutex
	group   *group // read once the unit runs
}

var _ runner.Detacher = (*instance)(nil)

// newInstance returns server id's instance, and starts its unit with spec,
// unless spec is nil: a unit that already runs.
func (r *Runner) newInstance(id int64, spec *runner.Spec) *instance {
	dir := filepath.Join(r.Runtime, serversState, strconv.FormatInt(id, 10))
	i := &instance{
		r:         r,
		id:        id,
		unit:      UnitName(id),
		socket:    filepath.Join(dir, SocketName),
		provision: filepath.Join(dir, ProvisionName),
		out:       make(chan []byte),
		Exit:      runner.NewExit(),
		detach:    make(chan struct{}),
	}
	go i.run(spec)
	return i
}

// run starts the unit with spec, unless it is nil, streams its console
// until it ends, and records how it ended.
func (i *instance) run(spec *runner.Spec) {
	var startErr error
	if spec != nil {
		startErr = i.start(*spec)
	}
	for startErr == nil && i.stream() {
	}
	close(i.out)
	switch {
	case startErr != nil:
		i.End(-1, fmt.Errorf("server %d: %w", i.id, startErr))
	case i.detached():
		i.End(-1, runner.ErrDetached)
	default:
		i.End(i.waitForEnd())
	}
}

// start starts the unit and, while systemctl start waits for it to be
// ready, hands its supervisor the spec and the template. systemctl start
// returns once the supervisor reports ready, or the start failed; a Stop
// meanwhile cancels the start job.
func (i *instance) start(s runner.Spec) error {
	started := make(chan struct{})
	var startErr error
	go func() {
		defer close(started)
		_, startErr = i.r.systemctl(context.Background(), "start", i.unit)
	}()
	if err := i.handOver(s, started); err != nil {
		// The supervisor would wait for the node until TimeoutStartSec.
		i.stopUnit()
		<-started
		return err
	}
	<-started
	return startErr
}

// handOver dials provision.sock until the supervisor answers or the start
// has ended, and provisions it if the unit's own supervisor serves it.
// Ending without a connection is no error: the start's result says why.
func (i *instance) handOver(s runner.Spec, started <-chan struct{}) error {
	conn, ok := i.dial(i.provision, func() bool { return !runner.Closed(started) }, started)
	if !ok {
		return nil
	}
	defer func() { _ = conn.Close() }()
	if err := i.checkPeer(conn, "activating"); err != nil {
		i.r.log().Warn("server unit refused the template", "unit", i.unit, "err", err)
		return fmt.Errorf("server %d: %w", i.id, err)
	}
	return Provision(conn, s)
}

// stream connects to the console and copies it to Output until the
// connection ends. It reports whether to connect again: the unit still runs,
// so the supervisor dropped this connection for a newer one or for falling
// behind.
func (i *instance) stream() bool {
	conn, ok := i.connect()
	if !ok {
		return false
	}
	_, _ = io.Copy(outWriter(i.out), conn) // until the connection ends, whatever the reason
	i.setConn(nil)
	_ = conn.Close()
	return !i.detached() && i.active()
}

// outWriter sends each write to an instance's Output, as a copy: the
// writer reuses its buffer. io.Copy never writes an empty chunk.
type outWriter chan<- []byte

func (w outWriter) Write(p []byte) (int, error) {
	w <- bytes.Clone(p)
	return len(p), nil
}

// connect dials the console until it answers, the unit is no longer
// running, or the instance detaches. A console that is not the unit's own
// is never used.
func (i *instance) connect() (net.Conn, bool) {
	conn, ok := i.dial(i.socket, i.active, i.detach)
	if !ok {
		return nil, false
	}
	if err := i.checkPeer(conn, ""); err != nil {
		_ = conn.Close()
		i.r.log().Warn("server console refused", "unit", i.unit, "err", err)
		return nil, false
	}
	i.setConn(conn)
	return conn, true
}

// dial dials the socket at path until it answers, keepTrying says to stop,
// or the instance detaches. It waits a poll interval between tries, or until
// wake closes.
func (i *instance) dial(path string, keepTrying func() bool, wake <-chan struct{}) (*net.UnixConn, bool) {
	for !i.detached() {
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if err == nil {
			return conn, true
		}
		if !keepTrying() {
			return nil, false
		}
		select {
		case <-time.After(i.r.poll()):
		case <-wake:
		}
	}
	return nil, false
}

// checkPeer makes sure the unit's main process, its supervisor, serves
// conn, and that the unit is in state, unless state is empty. The socket's
// directory belongs to the server's user, who could put a link to another
// server's socket there, or a socket of its own. The supervisor serves its
// provision socket only while its unit is activating: a unit that is
// already active may run java, so the peer check alone can't tell which of
// its sockets answered.
func (i *instance) checkPeer(conn *net.UnixConn, state string) error {
	return i.r.checkPeer(context.Background(), i.unit, conn, state)
}

// checkPeer makes sure unit's main process serves conn, and that unit is
// in state, unless state is empty.
func (r *Runner) checkPeer(ctx context.Context, unit string, conn *net.UnixConn, state string) error {
	cred, err := unixsock.Peer(conn)
	if err != nil {
		return fmt.Errorf("peer: %w", err)
	}
	props, err := r.show(ctx, unit, []string{"MainPID", "ActiveState"})
	if err != nil {
		return err
	}
	if main := props["MainPID"]; main == "0" || main != strconv.Itoa(int(cred.Pid)) {
		return fmt.Errorf("socket served by process %d, not the unit's main process %s", cred.Pid, main)
	}
	if active := props["ActiveState"]; state != "" && active != state {
		return fmt.Errorf("unit is %s, not %s", active, state)
	}
	return nil
}

func (i *instance) setConn(conn net.Conn) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.conn = conn
	if conn != nil && i.detached() {
		_ = conn.Close() // Detach raced with the dial
	}
}

// active reports whether the unit is starting, running or reloading.
func (i *instance) active() bool {
	props, err := i.show("ActiveState")
	if err != nil {
		i.r.log().Warn("server unit state", "unit", i.unit, "err", err)
		return false
	}
	switch props["ActiveState"] {
	case "active", "activating", "reloading":
		return true
	}
	return false
}

// waitForEnd reads the unit's state until it has ended, and returns its
// exit code.
func (i *instance) waitForEnd() (int, error) {
	code, err := i.r.waitForEnd(context.Background(), i.unit)
	if err != nil {
		return code, fmt.Errorf("server %d: %w", i.id, err)
	}
	return code, nil
}

// waitForEnd reads unit's state until it has ended or ctx ends, and
// returns its exit code.
func (r *Runner) waitForEnd(ctx context.Context, unit string) (int, error) {
	failures := 0
	for {
		props, err := r.show(ctx, unit, []string{"ActiveState", "ExecMainCode", "ExecMainStatus"})
		if err == nil {
			if code, done := unitExit(props); done {
				return code, nil
			}
			failures = 0
		} else if failures++; failures >= maxShowFailures {
			return -1, err
		}
		select {
		case <-time.After(r.poll()):
		case <-ctx.Done():
			return -1, ctx.Err()
		}
	}
}

func (i *instance) show(props ...string) (map[string]string, error) {
	return i.r.show(context.Background(), i.unit, props)
}

// show runs systemctl show on unit for props, with flags after them.
func (r *Runner) show(ctx context.Context, unit string, props []string, flags ...string) (map[string]string, error) {
	args := []string{"show", unit}
	for _, p := range props {
		args = append(args, "-p", p)
	}
	args = append(args, flags...)
	out, err := r.systemctl(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parseShow(out), nil
}

func (i *instance) detached() bool { return runner.Closed(i.detach) }

func (i *instance) SendCommand(cmd string) error {
	if i.Exited() {
		return runner.ErrExited
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.conn == nil {
		return fmt.Errorf("server %d: the console is not connected yet", i.id)
	}
	_ = i.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := i.conn.Write([]byte(cmd + "\n")); err != nil {
		return fmt.Errorf("server %d: send command: %w", i.id, err)
	}
	return nil
}

func (i *instance) Output() <-chan []byte { return i.out }

// Stop asks systemd to stop the unit, which has the supervisor stop java,
// and waits for the end or ctx. Safe to call more than once.
func (i *instance) Stop(ctx context.Context) error {
	i.stopUnit()
	select {
	case <-i.Done():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stopUnit asks systemd to stop the unit, once.
func (i *instance) stopUnit() {
	i.stopOnce.Do(func() { i.r.stopUnit(i.unit) })
}

// stopUnit asks systemd to stop unit, without waiting for it.
func (r *Runner) stopUnit(unit string) {
	if _, err := r.systemctl(context.Background(), "stop", "--no-block", unit); err != nil {
		r.log().Warn("stop unit", "unit", unit, "err", err)
	}
}

// Stats reports the unit's CPU time and memory, from its control group,
// and when its main process started.
func (i *instance) Stats() (runner.Stats, error) {
	if i.Exited() {
		return runner.Stats{}, runner.ErrExited
	}
	g, err := i.controlGroup()
	if err != nil {
		return runner.Stats{}, fmt.Errorf("stats: %w", err)
	}
	st, err := g.stats()
	if err != nil {
		return runner.Stats{}, fmt.Errorf("stats of %s: %w", i.unit, err)
	}
	return st, nil
}

// controlGroup returns the unit's control group, which it asks systemd for
// once the unit runs.
func (i *instance) controlGroup() (group, error) {
	i.groupMu.Lock()
	defer i.groupMu.Unlock()
	if i.group != nil {
		return *i.group, nil
	}
	// --timestamp=unix needs systemd 251: an older one fails only here, so
	// it runs servers without their stats.
	props, err := i.r.show(context.Background(), i.unit, []string{"ControlGroup", "ExecMainStartTimestamp"}, "--timestamp=unix")
	if err != nil {
		return group{}, err
	}
	path := props["ControlGroup"]
	if path == "" {
		return group{}, fmt.Errorf("%s has no control group: %w", i.unit, runner.ErrExited)
	}
	started, err := parseUnixTimestamp(props["ExecMainStartTimestamp"])
	if err != nil {
		return group{}, fmt.Errorf("%s: start: %w", i.unit, err)
	}
	i.group = &group{dir: filepath.Join(cmp.Or(i.r.Cgroup, defaultCgroup), path), started: started}
	return *i.group, nil
}

// Detach lets go of the server and leaves its unit running: the next
// cblstk finds it with Running.
func (i *instance) Detach() error {
	i.detachOnce.Do(func() {
		close(i.detach)
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.conn != nil {
			_ = i.conn.Close()
		}
	})
	return nil
}
