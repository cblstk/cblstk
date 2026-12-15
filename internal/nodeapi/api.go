package nodeapi

import (
	"context"
	"errors"
	"io"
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
	// Stats returns the latest sample of a server with a running process,
	// and its samples of the last hour.
	Stats(ctx context.Context, id int64) (Stats, error)
	// Watch returns every state change from now on, until ctx ends.
	Watch(ctx context.Context) <-chan StateEvent

	// Backup starts a backup of s's world, of kind, and returns; a running
	// server's world is saved first. Backups says how it went.
	Backup(ctx context.Context, s Server, kind BackupKind) error
	// RestoreBackup starts replacing s's world with its backup name, and
	// returns. Only a stopped or crashed server is restored.
	RestoreBackup(ctx context.Context, s Server, name BackupName) error
	// Backups returns server id's backups, its task and its last failure.
	Backups(ctx context.Context, id int64) (Backups, error)
	// OpenBackup opens server id's backup name for reading.
	OpenBackup(ctx context.Context, id int64, name BackupName) (io.ReadCloser, error)
	// DeleteBackup deletes server id's backup name.
	DeleteBackup(ctx context.Context, id int64, name BackupName) error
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

// Status is a server's state as the node sees it, and its task.
type Status struct {
	ServerID int64
	State    State
	Task     Task
}

// Stats is a running server's latest sample, when its process started, and
// the samples of the last hour of this run, oldest first.
type Stats struct {
	Sample
	StartedAt time.Time
	History   []Sample
}

// Sample is one reading of a running server, taken every 10 s.
type Sample struct {
	At         time.Time
	RSSBytes   int64
	CPUPercent float64 // of the whole machine, since the sample before
	Players    Players
}

// Players is a server's player count. Known is false when it could not be
// read, such as when the server did not answer a status ping.
type Players struct {
	Online, Max int
	Known       bool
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
