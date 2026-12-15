package nodeapi

import (
	"context"
	"errors"
	"time"
)

// API is what a node offers the panel. In v1 the node runs in-process; later
// the same interface is implemented by an HTTPS client for remote nodes.
type API interface {
	// ListServers returns the state of every server the node has run.
	ListServers(ctx context.Context) ([]Status, error)
	// StartServer starts s. The panel passes the full spec, so a node keeps
	// no server configuration of its own.
	StartServer(ctx context.Context, s Server) error
	// StopServer asks the server to stop and returns without waiting for it.
	StopServer(ctx context.Context, id int64) error
	// SendCommand writes one console command to the server.
	SendCommand(ctx context.Context, id int64, cmd string) error
	// StreamConsole returns the recent console output and a channel of live
	// output. The channel closes when ctx ends, the server exits, or the
	// reader falls too far behind.
	StreamConsole(ctx context.Context, id int64) (history []byte, live <-chan []byte, err error)
	// Stats returns resource usage of a server with a running process.
	Stats(ctx context.Context, id int64) (Stats, error)
	// Watch returns every state change from now on, until ctx ends.
	Watch(ctx context.Context) <-chan StateEvent
}

// Server is everything a node needs to run one Minecraft server.
type Server struct {
	ID         int64
	Dir        string   // working directory, holds the jar and world
	Jar        string   // file name of the server jar inside Dir
	JavaPath   string   // java binary
	JavaArgs   []string // extra JVM arguments, before -Xmx and -jar
	MemLimitMB int
	Port       int // the server's port, passed as --port
}

// Status is a server's state as the node sees it.
type Status struct {
	ServerID int64
	State    State
}

// Stats is the resource usage of a running server.
type Stats struct {
	RSSBytes int64
}

// StateEvent records one state change.
type StateEvent struct {
	ServerID int64
	From, To State
	At       time.Time
	ExitCode int // set when the change was caused by the process exiting
}

// Errors returned by API implementations, wrapped with context.
var (
	ErrUnknownServer  = errors.New("unknown server")
	ErrNotRunning     = errors.New("server has no running process")
	ErrInvalidCommand = errors.New("invalid console command")
)
