package runner

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// Default timings for stopping a server.
const (
	// DefaultStopTimeout is how long a server gets to stop after the "stop"
	// command before it is sent SIGTERM. It matches TimeoutStopSec of the
	// existing systemd units.
	DefaultStopTimeout = 90 * time.Second
	// DefaultKillGrace is how long a server gets after SIGTERM before SIGKILL.
	DefaultKillGrace = 10 * time.Second
)

// Errors returned by runners and instances, wrapped with context.
var (
	ErrInvalidSpec = errors.New("invalid server spec")
	ErrExited      = errors.New("server process has exited")
	// ErrDetached is what Wait returns after Detach: the server may still
	// be running, so there is no exit to report.
	ErrDetached = errors.New("detached from the server, which keeps running")
)

// Runner starts server processes.
type Runner interface {
	Start(ctx context.Context, s Spec) (Instance, error)
}

// Persistent is a runner whose servers outlive the node, such as the
// systemd runner: a new node finds the ones still running.
type Persistent interface {
	Runner
	// Running returns an instance for every server still running.
	Running(ctx context.Context) ([]Adopted, error)
}

// Adopted is a running server a Persistent runner found.
type Adopted struct {
	ID   int64
	Inst Instance
}

// Detacher is an instance that can let go of its server and leave it
// running. After Detach, Output closes and Wait returns -1 and ErrDetached.
type Detacher interface {
	Detach() error
}

// Instance is one running server process.
type Instance interface {
	// SendCommand writes cmd and a newline to the server's console.
	SendCommand(cmd string) error
	// Output delivers raw console bytes (stdout and stderr) and closes when
	// the process's output ends. It must be drained, or the server blocks.
	Output() <-chan []byte
	// Stop sends "stop", then SIGTERM after the stop timeout, then SIGKILL
	// after the kill grace. It returns when the process has exited or ctx
	// ends; the escalation continues either way. Safe to call more than once.
	Stop(ctx context.Context) error
	// Wait blocks until the process exits and returns its exit code: -1
	// when a signal ended it, or when there is none, such as after a start
	// that failed or a Detach, with an error that says why. Safe to call
	// more than once.
	Wait() (exitCode int, err error)
	// Stats reports resource usage while the process runs.
	Stats() (Stats, error)
}

// Spec describes one server process.
type Spec struct {
	ID          int64    // the server's ID; the systemd runner names its unit after it
	Dir         string   // working directory; must be inside the runner's root
	JavaPath    string   // java binary, looked up in PATH when it has no slash
	JavaArgs    []string // extra JVM arguments, before -Xmx and -jar
	Jar         string   // plain file name of the jar inside Dir
	ArgsFile    string   // if set, Jar is an installer, and this is what it leaves in Dir to start the server from
	MemLimitMB  int      // passed as -Xmx
	Port        int      // passed as --port: server.properties' server-port is not used
	StopTimeout time.Duration
}

// CheckPort refuses a port outside 1 to 65535.
func CheckPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: port %d", ErrInvalidSpec, port)
	}
	return nil
}

// CheckArgsFile refuses an args file that is not one an installer leaves:
// a unix_args.txt under libraries, in the server's directory. None is fine.
func CheckArgsFile(name string) error {
	if name == "" {
		return nil
	}
	clean := path.Clean(name) == name && strings.HasPrefix(name, "libraries/")
	if !clean || path.Base(name) != "unix_args.txt" {
		return fmt.Errorf("%w: args file %q", ErrInvalidSpec, name)
	}
	return nil
}

// Stats is the resource usage of a server process.
type Stats struct {
	RSSBytes  int64
	CPUTime   time.Duration // user and system time since the start
	StartedAt time.Time
}

// Exit records how an instance ended. An instance embeds it, made by
// NewExit, which gives it Wait; its own goroutine calls End once.
type Exit struct {
	done chan struct{}
	code int
	err  error
}

// NewExit returns an Exit that has not happened yet.
func NewExit() Exit { return Exit{done: make(chan struct{})} }

// End records the exit code and error, and wakes every waiter.
func (e *Exit) End(code int, err error) {
	e.code, e.err = code, err
	close(e.done)
}

// Wait returns the exit code and error once the instance has ended.
func (e *Exit) Wait() (int, error) {
	<-e.done
	return e.code, e.err
}

// Done is closed once the instance has ended.
func (e *Exit) Done() <-chan struct{} { return e.done }

// Exited reports whether the instance has ended, without waiting.
func (e *Exit) Exited() bool { return Closed(e.done) }

// Closed reports whether ch is closed, without waiting.
func Closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
