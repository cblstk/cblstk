package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/console"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

const (
	// DefaultBackupMaxMB caps one backup when Options does not.
	DefaultBackupMaxMB = 10240
	// minFreeBytes is what a backup leaves free on its filesystem.
	minFreeBytes = 1 << 30
	// freeCheckEvery is how many bytes a backup writes between two looks
	// at the free space.
	freeCheckEvery = 64 << 20
	// saveTimeout bounds a running server's save before a live backup.
	saveTimeout  = 2 * time.Minute
	backupSuffix = ".tar.gz"
	partSuffix   = ".part"
)

// Backup starts a backup of s's world, of kind, and returns. A stopped or
// crashed server is packed as it is. A running one is told save-off, then,
// once it answers, save-all flush, and packed once it logs that it saved
// the game, each within two minutes; then it is told save-on, whatever
// happened. Backups reports
// how it went. The backup is written to a part file, renamed when it is
// whole: it may take at most the cap, and must leave 1 GiB free.
func (n *Local) Backup(_ context.Context, s nodeapi.Server, kind nodeapi.BackupKind) error {
	if kind != nodeapi.BackupManual && kind != nodeapi.BackupAuto {
		return fmt.Errorf("back up server %d: unknown kind %v", s.ID, kind)
	}
	worlds, err := n.worlds()
	if err != nil {
		return fmt.Errorf("back up server %d: %w", s.ID, err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.taskServer(s.ID)
	if err != nil {
		return fmt.Errorf("back up server %d: %w", s.ID, err)
	}
	if !srv.state.CanBackUp() {
		return fmt.Errorf("back up server %d: %w", s.ID, nodeapi.ErrBusy)
	}
	var inst runner.Instance // set while it runs: its world is saved first
	if srv.state == nodeapi.StateRunning {
		inst = srv.inst
	}
	name := nodeapi.NewBackupName(time.Now(), kind)
	spec := runnerSpec(s)
	pack := func(w io.Writer) error { return worlds.Pack(n.background, spec, w) }
	if inst != nil {
		pack = n.saved(inst, srv.console, pack)
	}
	n.startTask(srv, nodeapi.TaskBackup, name, func() error { return n.store(s.ID, name, pack) })
	return nil
}

// RestoreBackup starts replacing s's world with its backup name, and
// returns. Only a stopped or crashed server is restored. Backups reports
// how it went.
func (n *Local) RestoreBackup(_ context.Context, s nodeapi.Server, name nodeapi.BackupName) error {
	worlds, err := n.worlds()
	if err != nil {
		return fmt.Errorf("restore server %d: %w", s.ID, err)
	}
	path := n.backupPath(s.ID, name)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("restore server %d from %s: %w", s.ID, name, noBackup(err))
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.idleServer(s.ID)
	if err != nil {
		return fmt.Errorf("restore server %d: %w", s.ID, err)
	}
	spec := runnerSpec(s)
	n.startTask(srv, nodeapi.TaskRestore, name, func() error { return n.restoreFile(worlds, spec, path) })
	return nil
}

// restoreFile replaces the world of spec with the backup in the file path.
func (n *Local) restoreFile(worlds runner.Worlds, spec runner.Spec, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return worlds.Restore(n.background, spec, f)
}

// Backups returns server id's backups, newest first, its task, and how its
// last task ended. It reads the task before the list: a task that has
// ended has renamed its backup, so the list never lacks the backup of a
// task it reports done.
func (n *Local) Backups(_ context.Context, id int64) (nodeapi.Backups, error) {
	var b nodeapi.Backups
	n.mu.Lock()
	if srv := n.servers[id]; srv != nil {
		b.Task, b.Last = srv.task, srv.last
	}
	n.mu.Unlock()
	list, err := n.listBackups(id)
	if err != nil {
		return nodeapi.Backups{}, fmt.Errorf("backups of server %d: %w", id, err)
	}
	b.List = list
	return b, nil
}

// OpenBackup opens server id's backup name for reading.
func (n *Local) OpenBackup(_ context.Context, id int64, name nodeapi.BackupName) (io.ReadCloser, error) {
	f, err := os.Open(n.backupPath(id, name))
	if err != nil {
		return nil, fmt.Errorf("open backup %s of server %d: %w", name, id, noBackup(err))
	}
	return f, nil
}

// DeleteBackup deletes server id's backup name.
func (n *Local) DeleteBackup(_ context.Context, id int64, name nodeapi.BackupName) error {
	if err := os.Remove(n.backupPath(id, name)); err != nil {
		return fmt.Errorf("delete backup %s of server %d: %w", name, id, noBackup(err))
	}
	return nil
}

// noBackup is ErrNoBackup for a backup that does not exist, or err.
func noBackup(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nodeapi.ErrNoBackup
	}
	return err
}

// worlds is the runner, if it can pack and restore worlds.
func (n *Local) worlds() (runner.Worlds, error) {
	w, ok := n.runner.(runner.Worlds)
	if !ok {
		return nil, fmt.Errorf("this runner keeps no backups: %w", errors.ErrUnsupported)
	}
	return w, nil
}

// taskServer returns server id for a new task, unless the node is closed
// or the server has a task or a file request already. n.mu must be held.
func (n *Local) taskServer(id int64) (*server, error) {
	if n.closed {
		return nil, ErrClosed
	}
	srv := n.server(id)
	if srv.task != nodeapi.TaskNone || n.files[id] != nil {
		return nil, nodeapi.ErrBusy
	}
	n.servers[id] = srv
	return srv, nil
}

// idleServer is taskServer for a task that replaces the server's files: it
// refuses a server with a process, which uses them. n.mu must be held.
func (n *Local) idleServer(id int64) (*server, error) {
	srv, err := n.taskServer(id)
	switch {
	case err != nil:
		return nil, err
	case srv.state == nodeapi.StateRunning:
		return nil, nodeapi.ErrRunning
	case !srv.state.CanRestore():
		return nil, nodeapi.ErrBusy
	}
	return srv, nil
}

// startTask runs work as srv's task in the background; backup is the one
// it is about, if any. n.mu must be held.
func (n *Local) startTask(srv *server, task nodeapi.Task, backup nodeapi.BackupName, work func() error) {
	srv.task = task
	n.tasks.Go(func() { n.endTask(srv, task, backup, work()) })
}

// endTask records how srv's task ended, until the next one ends, and logs
// a failure's cause.
func (n *Local) endTask(srv *server, task nodeapi.Task, backup nodeapi.BackupName, err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv.task = nodeapi.TaskNone
	srv.last = nodeapi.LastTask{Task: task, Backup: backup, At: time.Now(), Failed: err != nil}
	if err != nil {
		n.cfg.log.Warn("server task failed", "server", srv.id, "task", task, "err", err)
	}
}

// saved wraps pack so that it packs a running server's world once the
// server has saved it and stopped writing it, and has the server write it
// again afterwards. A save line can still be on its way to the console
// when the backup starts, so only one logged after the answer to save-off
// counts: the console keeps the server's order.
func (n *Local) saved(inst runner.Instance, buf *console.Buffer, pack func(io.Writer) error) func(io.Writer) error {
	return func(w io.Writer) error {
		_, live, cancel := buf.Subscribe() // before save-off, so its answer is seen
		defer cancel()
		if err := inst.SendCommand("save-off"); err != nil {
			return fmt.Errorf("save-off: %w", err)
		}
		defer func() {
			if err := inst.SendCommand("save-on"); err != nil {
				n.cfg.log.Warn("save-on after a backup: the server does not save its world until it restarts", "err", err)
			}
		}()
		lines := lineDetector{pattern: saveOffPattern}
		if err := n.waitForLine(live, &lines, "answer save-off"); err != nil {
			return err
		}
		if err := inst.SendCommand("save-all flush"); err != nil {
			return fmt.Errorf("save-all: %w", err)
		}
		lines.pattern = savedPattern
		if err := n.waitForLine(live, &lines, "save its world"); err != nil {
			return err
		}
		return pack(w)
	}
}

// waitForLine reads live output until lines finds its line, within the
// save timeout or until the node shuts down. what says what the server
// failed to do, for the error.
func (n *Local) waitForLine(live <-chan []byte, lines *lineDetector, what string) error {
	timeout := n.cfg.saveTimeout
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case chunk, ok := <-live:
			if !ok {
				return fmt.Errorf("the console ended before the server did %s", what)
			}
			if lines.feed(chunk) {
				return nil
			}
		case <-timer.C:
			return fmt.Errorf("the server did not %s within %v", what, timeout)
		case <-n.background.Done():
			return n.background.Err()
		}
	}
}

// store writes server id's backup name with pack: to a part file, which
// becomes the backup only once it is whole. A backup never replaces
// another.
func (n *Local) store(id int64, name nodeapi.BackupName, pack func(io.Writer) error) error {
	final := n.backupPath(id, name)
	return n.withPart(id, final+partSuffix, pack, func(part string) error { return os.Link(part, final) })
}

// withPart has write fill the new file part among server id's backups, within
// the limits of a backup, and then use do with it what it is for. Afterwards it
// is gone, whatever happened, or at the node's next start.
func (n *Local) withPart(id int64, part string, write func(io.Writer) error, use func(part string) error) error {
	dir := n.backupDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = write(&capWriter{w: f, max: n.cfg.backupMax, minFree: n.cfg.minFree, free: func() (uint64, error) { return n.cfg.free(dir) }})
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = use(part)
	}
	return errors.Join(err, os.Remove(part))
}

// capWriter writes to w until max bytes, or until its filesystem has less
// than minFree bytes free, which it looks at every freeCheckEvery bytes.
type capWriter struct {
	w       io.Writer
	max     int64
	minFree uint64
	free    func() (uint64, error)

	written int64
	looked  bool  // at the free space, once
	checked int64 // written at the last look
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.written+int64(len(p)) > c.max {
		return 0, fmt.Errorf("at most %d MB", c.max>>20)
	}
	if !c.looked || c.written-c.checked >= freeCheckEvery {
		if err := c.checkFree(); err != nil {
			return 0, err
		}
	}
	n, err := c.w.Write(p)
	c.written += int64(n)
	return n, err
}

func (c *capWriter) checkFree() error {
	c.looked, c.checked = true, c.written
	free, err := c.free()
	switch {
	case err != nil:
		return fmt.Errorf("free space: %w", err)
	case free < c.minFree:
		return fmt.Errorf("less than %d MB of disk space free", c.minFree>>20)
	}
	return nil
}

// freeSpace is the bytes an unprivileged user may still write on dir's
// filesystem.
func freeSpace(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// listBackups reads server id's backups from its directory, newest first.
// Anything else there, such as a part file, is left out.
func (n *Local) listBackups(id int64) ([]nodeapi.Backup, error) {
	entries, err := os.ReadDir(n.backupDir(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []nodeapi.Backup
	for _, e := range entries {
		if b, ok := asBackup(e); ok {
			list = append(list, b)
		}
	}
	slices.SortFunc(list, func(a, b nodeapi.Backup) int { return b.Name.At().Compare(a.Name.At()) })
	return list, nil
}

// asBackup reads a directory entry as a backup: a regular file whose name
// is a backup name and the suffix.
func asBackup(e fs.DirEntry) (nodeapi.Backup, bool) {
	base, ok := strings.CutSuffix(e.Name(), backupSuffix)
	if !ok || !e.Type().IsRegular() {
		return nodeapi.Backup{}, false
	}
	name, err := nodeapi.ParseBackupName(base)
	if err != nil {
		return nodeapi.Backup{}, false
	}
	info, err := e.Info()
	if err != nil {
		return nodeapi.Backup{}, false
	}
	return nodeapi.Backup{Name: name, Size: info.Size()}, true
}

func (n *Local) backupDir(id int64) string {
	return filepath.Join(n.cfg.backups, strconv.FormatInt(id, 10))
}

func (n *Local) backupPath(id int64, name nodeapi.BackupName) string {
	return filepath.Join(n.backupDir(id), name.String()+backupSuffix)
}

// prepareBackups makes the backups directory, mode 0700, and removes the
// part files of backups a crash cut short.
func prepareBackups(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	parts, err := filepath.Glob(filepath.Join(dir, "*", "*"+backupSuffix+partSuffix))
	if err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	var errs []error
	for _, p := range parts {
		errs = append(errs, os.Remove(p))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	return nil
}
