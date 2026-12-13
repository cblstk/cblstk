package systemd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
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
	Specs   string // where the units read their specs: <data>/specs
	Runtime string // the manager's runtime directory: /run, or $XDG_RUNTIME_DIR for ModeUser
	Log     *slog.Logger

	// Systemctl runs systemctl with args and returns its output; nil runs
	// the real one. For tests.
	Systemctl func(ctx context.Context, args ...string) (string, error)
	// PollInterval overrides defaultPoll, for tests.
	PollInterval time.Duration
}

var _ runner.Persistent = (*Runner)(nil)

// Start writes the spec, sets the unit's memory limit and returns. The
// instance then starts the unit and connects to its console in the
// background, so a slow start never holds up the node: a start systemd
// refuses shows as an exit, with its cause in Wait's error.
func (r *Runner) Start(ctx context.Context, s runner.Spec) (runner.Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkSpec(s); err != nil {
		return nil, err
	}
	if err := WriteSpec(r.Specs, s); err != nil {
		return nil, fmt.Errorf("start server %d: %w", s.ID, err)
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
	return r.newInstance(s.ID, true), nil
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
		adopted = append(adopted, runner.Adopted{ID: id, Inst: r.newInstance(id, false)})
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
	return runner.CheckJar(s.Dir, s.Jar)
}

// WriteSpec writes s for its unit to read, readable by every user, since
// the server's user is not the node's. It replaces the file whole, so the
// unit never reads half of one.
func WriteSpec(specs string, s runner.Spec) error {
	data, err := json.Marshal(specFile{Template: s.Dir, JavaPath: s.JavaPath, JavaArgs: s.JavaArgs, Jar: s.Jar, MemLimitMB: s.MemLimitMB})
	if err != nil {
		return fmt.Errorf("spec: %w", err)
	}
	tmp, err := os.CreateTemp(specs, ".spec-*")
	if err != nil {
		return fmt.Errorf("spec: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails once renamed
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("spec: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("spec: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("spec: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(specs, specName(s.ID))); err != nil {
		return fmt.Errorf("spec: %w", err)
	}
	return nil
}

func (r *Runner) log() *slog.Logger {
	if r.Log == nil {
		return slog.Default()
	}
	return r.Log
}

func (r *Runner) poll() time.Duration {
	if r.PollInterval > 0 {
		return r.PollInterval
	}
	return defaultPoll
}

// instance is one server's unit, seen from the node through its console
// socket.
type instance struct {
	r      *Runner
	id     int64
	unit   string
	socket string

	out      chan []byte
	done     chan struct{} // closed once the unit has ended or the instance detached
	exitCode int           // valid once done is closed
	exitErr  error         // valid once done is closed

	detach     chan struct{}
	detachOnce sync.Once
	stopOnce   sync.Once

	mu   sync.Mutex
	conn net.Conn // the console connection, nil between connections
}

var _ runner.Detacher = (*instance)(nil)

func (r *Runner) newInstance(id int64, start bool) *instance {
	i := &instance{
		r:      r,
		id:     id,
		unit:   UnitName(id),
		socket: filepath.Join(r.Runtime, serversState, strconv.FormatInt(id, 10), SocketName),
		out:    make(chan []byte),
		done:   make(chan struct{}),
		detach: make(chan struct{}),
	}
	go i.run(start)
	return i
}

// run starts the unit if asked, streams its console until it ends, and
// records how it ended.
func (i *instance) run(start bool) {
	var startErr error
	if start {
		// systemctl start returns once the supervisor reports ready, or
		// the start failed. A Stop meanwhile cancels the start job.
		_, startErr = i.r.systemctl(context.Background(), "start", i.unit)
	}
	for startErr == nil && i.stream() {
	}
	close(i.out)
	switch {
	case startErr != nil:
		i.exitCode, i.exitErr = -1, fmt.Errorf("server %d: %w", i.id, startErr)
	case i.detached():
		i.exitCode, i.exitErr = -1, runner.ErrDetached
	default:
		i.exitCode, i.exitErr = i.waitForEnd()
	}
	close(i.done)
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
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			i.out <- append([]byte(nil), buf[:n]...)
		}
		if err != nil {
			break
		}
	}
	i.setConn(nil)
	_ = conn.Close()
	return !i.detached() && i.active()
}

// connect dials the console until it answers, the unit is no longer
// running, or the instance detaches. A console that is not the unit's own
// is never used.
func (i *instance) connect() (net.Conn, bool) {
	for !i.detached() {
		conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: i.socket, Net: "unix"})
		if err == nil {
			if err := i.checkPeer(conn); err != nil {
				_ = conn.Close()
				i.r.log().Warn("server console refused", "unit", i.unit, "err", err)
				return nil, false
			}
			i.setConn(conn)
			return conn, true
		}
		if !i.active() {
			return nil, false
		}
		select {
		case <-time.After(i.r.poll()):
		case <-i.detach:
		}
	}
	return nil, false
}

// checkPeer makes sure the unit's main process, its supervisor, serves
// conn. The socket's directory belongs to the server's user, who could put
// a link to another server's console there, or a socket of its own.
func (i *instance) checkPeer(conn *net.UnixConn) error {
	cred, err := peerCred(conn)
	if err != nil {
		return fmt.Errorf("console peer: %w", err)
	}
	props, err := i.show("MainPID")
	if err != nil {
		return err
	}
	if main := props["MainPID"]; main == "0" || main != strconv.Itoa(int(cred.Pid)) {
		return fmt.Errorf("console served by process %d, not the unit's main process %s", cred.Pid, main)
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
	failures := 0
	for {
		props, err := i.show("ActiveState", "ExecMainCode", "ExecMainStatus")
		if err == nil {
			if code, done := unitExit(props); done {
				return code, nil
			}
			failures = 0
		} else if failures++; failures >= maxShowFailures {
			return -1, fmt.Errorf("server %d: %w", i.id, err)
		}
		time.Sleep(i.r.poll())
	}
}

func (i *instance) show(props ...string) (map[string]string, error) {
	args := []string{"show", i.unit}
	for _, p := range props {
		args = append(args, "-p", p)
	}
	out, err := i.r.systemctl(context.Background(), args...)
	if err != nil {
		return nil, err
	}
	return parseShow(out), nil
}

func (i *instance) detached() bool {
	select {
	case <-i.detach:
		return true
	default:
		return false
	}
}

func (i *instance) exited() bool {
	select {
	case <-i.done:
		return true
	default:
		return false
	}
}

func (i *instance) SendCommand(cmd string) error {
	if i.exited() {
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
	i.stopOnce.Do(func() {
		if _, err := i.r.systemctl(context.Background(), "stop", "--no-block", i.unit); err != nil {
			i.r.log().Warn("stop server unit", "unit", i.unit, "err", err)
		}
	})
	select {
	case <-i.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (i *instance) Wait() (int, error) {
	<-i.done
	return i.exitCode, i.exitErr
}

// Stats reports the unit's memory use (its cgroup's memory.current).
func (i *instance) Stats() (runner.Stats, error) {
	if i.exited() {
		return runner.Stats{}, runner.ErrExited
	}
	props, err := i.show("MemoryCurrent")
	if err != nil {
		return runner.Stats{}, fmt.Errorf("stats: %w", err)
	}
	mem, err := strconv.ParseInt(props["MemoryCurrent"], 10, 64)
	if err != nil {
		return runner.Stats{}, fmt.Errorf("stats: memory %q: %w", props["MemoryCurrent"], errors.Join(runner.ErrExited, err))
	}
	return runner.Stats{RSSBytes: mem}, nil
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
