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
	// A sleeping server stops at once, and its port is let go.
	StopServer(ctx context.Context, id int64) error
	// UpdateServer hands the node s's current spec without starting it, for
	// a server it runs or keeps asleep: its port and when it sleeps. A
	// server the node does not know gets its spec with its next start.
	UpdateServer(ctx context.Context, s Server) error
	// SleepServer puts s to sleep: a running server stops first, a stopped
	// one sleeps at once. While it sleeps the node answers on its port, and
	// a player who joins starts it.
	SleepServer(ctx context.Context, s Server) error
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

	// InstallServer starts downloading d into s's directory, which it makes
	// if it is missing, and returns. It accepts the Minecraft EULA there: the
	// panel asks an admin first. Only a server without a process is
	// installed. Backups says how it went.
	InstallServer(ctx context.Context, s Server, d Download) error

	// InstallPack is InstallServer for a new server made from the modpack
	// p. The jar comes last: without it the server can't start, and with it
	// nothing of p is installed again.
	InstallPack(ctx context.Context, s Server, d Download, p Modpack) error

	// UpdatePack starts bringing s, which has run, from one version of its
	// modpack to another with u, and d as its jar, and returns. Nothing in
	// s's world changes until all of it is there and has its hash, and s's
	// old jar stays. Doing the same again finishes what was cut short. Only
	// a server without a process is updated. Backups says how it went.
	UpdatePack(ctx context.Context, s Server, d Download, u PackUpdate) error

	// InstallFiles starts downloading files into s's folders, and returns.
	// Nothing in s changes until every download is whole and has its hash.
	// A running server gets new files, but none is replaced: ErrRunning.
	// Backups says how it went.
	InstallFiles(ctx context.Context, s Server, files []FileInstall) error

	// DeleteServer removes s's world, directory and backups for good, and
	// forgets s. It returns once they are gone. Only a server without a
	// process or a task is deleted. After an error it can be called again,
	// whatever is left.
	DeleteServer(ctx context.Context, s Server) error

	// Backup starts a backup of s's world, of kind, and returns; a running
	// server's world is saved first. Backups says how it went.
	Backup(ctx context.Context, s Server, kind BackupKind) error
	// RestoreBackup starts replacing s's world with its backup name, and
	// returns. Only a stopped or crashed server is restored.
	RestoreBackup(ctx context.Context, s Server, name BackupName) error
	// RestoreCopy replaces s's world with the backup that content has, one
	// from elsewhere, and returns once that has ended. All of content is
	// stored and checked first: until then s's world is as it was, and ctx
	// can end it. What it reads must end with ctx too. s has a restore task
	// from the start. Only a stopped or crashed server is restored.
	RestoreCopy(ctx context.Context, s Server, content io.Reader) error
	// Backups returns server id's backups, its task and its last failure.
	Backups(ctx context.Context, id int64) (Backups, error)
	// OpenBackup opens server id's backup name for reading.
	OpenBackup(ctx context.Context, id int64, name BackupName) (io.ReadCloser, error)
	// DeleteBackup deletes server id's backup name.
	DeleteBackup(ctx context.Context, id int64, name BackupName) error

	// The files of a server, by their path in its own folder: the world
	// Backup packs. One request for a server is served at a time, and
	// none while it has a task: ErrBusy. Links are never followed. While
	// the server runs, its world data and lists don't change, and nothing
	// is moved or removed: ErrRunning. It doesn't start during a change.

	// ListFiles returns what is in the folder dir.
	ListFiles(ctx context.Context, s Server, dir FilePath) (FileList, error)
	// SumFiles returns the regular files in the folder dir, by name, and
	// what each hashes to. It reads them all.
	SumFiles(ctx context.Context, s Server, dir FilePath) ([]FileSum, error)
	// ReadFile gives open the size of the file p, then writes the file to
	// what open returns.
	ReadFile(ctx context.Context, s Server, p FilePath, open FileSink) error
	// WriteFile writes content to the file p, if rule lets it. After an
	// error p is as it was.
	WriteFile(ctx context.Context, s Server, p FilePath, rule WriteRule, content io.Reader) error
	// MakeDir makes the folder p.
	MakeDir(ctx context.Context, s Server, p FilePath) error
	// MoveFile moves or renames from to to, which must be free.
	MoveFile(ctx context.Context, s Server, from, to FilePath) error
	// RemoveFile removes p, with all a folder holds.
	RemoveFile(ctx context.Context, s Server, p FilePath) error
}

// Server is everything a node needs to run one Minecraft server.
type Server struct {
	ID         int64
	Dir        string   // working directory, holds the jar and world
	Jar        string   // file name of the server jar inside Dir
	ArgsFile   string   // if set, Jar is an installer, and this is what it leaves in Dir to start the server from
	JavaPath   string   // java binary
	JavaArgs   []string // extra JVM arguments, before -Xmx and -jar
	MemLimitMB int
	Port       int           // the server's port, passed as --port
	SleepAfter time.Duration // how long it runs with nobody on before it sleeps; 0 for never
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
