package nodeapi

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Task is what a node is doing with a server's files, besides running it.
// A server has at most one at a time.
type Task string

// The tasks; TaskNone means none.
const (
	TaskNone    Task = ""
	TaskBackup  Task = "backup"
	TaskRestore Task = "restore"
	TaskInstall Task = "install"
	TaskDelete  Task = "delete"
	TaskContent Task = "content" // mods, plugins or data packs
	TaskPack    Task = "pack"    // another version of the modpack
)

// BackupKind says who asked for a backup: someone, by hand, or the
// schedule. Only scheduled backups are pruned.
type BackupKind int

// The backup kinds.
const (
	BackupManual BackupKind = iota + 1
	BackupAuto
)

func (k BackupKind) String() string {
	switch k {
	case BackupManual:
		return "manual"
	case BackupAuto:
		return "auto"
	}
	return fmt.Sprintf("BackupKind(%d)", int(k))
}

// BackupName names one backup of a server: when it was made, to the UTC
// second, and its kind, as in 20261215T103000Z-manual. Only NewBackupName
// and ParseBackupName make one, so a BackupName is always a plain file
// name.
type BackupName struct {
	at   time.Time
	kind BackupKind
}

// backupTime is the layout of a backup name's time.
const backupTime = "20060102T150405Z"

var backupNamePattern = regexp.MustCompile(`^([0-9]{8}T[0-9]{6}Z)-(manual|auto)$`)

// ErrInvalidBackupName is ParseBackupName's error.
var ErrInvalidBackupName = errors.New("not a backup name")

// NewBackupName is the name of a backup of kind made at at.
func NewBackupName(at time.Time, kind BackupKind) BackupName {
	return BackupName{at: at.UTC().Truncate(time.Second), kind: kind}
}

// ParseBackupName reads a name as BackupName.String writes it.
func ParseBackupName(s string) (BackupName, error) {
	m := backupNamePattern.FindStringSubmatch(s)
	if m == nil {
		return BackupName{}, fmt.Errorf("%w: %q", ErrInvalidBackupName, s)
	}
	at, err := time.Parse(backupTime, m[1])
	if err != nil {
		return BackupName{}, fmt.Errorf("%w: %q", ErrInvalidBackupName, s)
	}
	kind := BackupManual
	if m[2] == BackupAuto.String() {
		kind = BackupAuto
	}
	return BackupName{at: at, kind: kind}, nil
}

// At is when the backup was made, in UTC.
func (n BackupName) At() time.Time { return n.at }

// Kind is the backup's kind.
func (n BackupName) Kind() BackupKind { return n.kind }

func (n BackupName) String() string { return n.at.Format(backupTime) + "-" + n.kind.String() }

// Backup is one backup of a server, as the node keeps it.
type Backup struct {
	Name BackupName
	Size int64 // bytes
}

// Backups is what a node knows of a server's backups: the backups,
// newest first, the task it runs, and how its last task ended.
type Backups struct {
	List []Backup
	Task Task
	Last LastTask
}

// LastTask is how a server's last task ended, since the node started. The
// node logs why a task failed.
type LastTask struct {
	Task   Task       // TaskNone until a task has ended
	Backup BackupName // the backup it made, or restored the world from; none for a copy from elsewhere, an install, content or a pack without one
	At     time.Time  // when it ended
	Failed bool
}

// Errors of the backup methods, wrapped with context.
var (
	// ErrBusy: the server has a task running, or is starting or stopping.
	ErrBusy = errors.New("server is busy: try again in a minute")
	// ErrRunning: a running server's world and jar are never replaced.
	ErrRunning = errors.New("server is running: stop it first")
	// ErrNoBackup: the server has no backup of that name.
	ErrNoBackup = errors.New("no such backup")
)

// CanBackUp reports whether a server in state s can be backed up: one
// without a process as it is, a running one once it has saved its world.
// A starting or stopping one is busy.
func (s State) CanBackUp() bool {
	return s == StateRunning || s.CanRestore()
}

// CanRestore reports whether a server in state s can have its world
// replaced: no process uses it.
func (s State) CanRestore() bool {
	return s == StateStopped || s == StateCrashed || s == StateSleeping
}
