package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
)

// maxCopyWait is the longest that copying waits after failures.
const maxCopyWait = time.Hour

// CopyFile names an off-site copy of a backup, as
// <install>/<server id>/<backup>.<server name>.tar.gz.age. Only this package
// makes one, so its String is always such a path.
type CopyFile struct {
	install string // the folder of the cblstk that made it
	server  int64  // the server's id there
	base    copyName
}

// copyName is a copy's name in its server's folder.
type copyName struct {
	backup nodeapi.BackupName
	server string // the server's name when the copy was made
}

const copySuffix = ".tar.gz.age"

var (
	copyFilePattern = regexp.MustCompile(`^(` + installPrefix + `[a-z0-9]{20,64})/([1-9][0-9]{0,18})/([^/]+)$`)
	copyNamePattern = regexp.MustCompile(`^([^.]+)\.([a-z0-9-]{1,32})\.tar\.gz\.age$`)
)

// ParseCopyFile reads a name as CopyFile.String writes it. The error is
// offsite.ErrNotFound: no copy has another name.
func ParseCopyFile(s string) (CopyFile, error) {
	m := copyFilePattern.FindStringSubmatch(s)
	if m == nil {
		return CopyFile{}, fmt.Errorf("copy %q: %w", s, offsite.ErrNotFound)
	}
	id, idErr := strconv.ParseInt(m[2], 10, 64)
	base, err := parseCopyName(m[3])
	if err != nil || idErr != nil {
		return CopyFile{}, fmt.Errorf("copy %q: %w", s, offsite.ErrNotFound)
	}
	return CopyFile{install: m[1], server: id, base: base}, nil
}

func parseCopyName(s string) (copyName, error) {
	m := copyNamePattern.FindStringSubmatch(s)
	if m == nil {
		return copyName{}, fmt.Errorf("copy %q: %w", s, offsite.ErrNotFound)
	}
	backup, err := nodeapi.ParseBackupName(m[1])
	return copyName{backup: backup, server: m[2]}, err
}

func (n copyName) String() string { return n.backup.String() + "." + n.server + copySuffix }

func (f CopyFile) String() string {
	return f.Folder() + "/" + f.base.String()
}

// Folder is where f is at the storage: that of the server, in that of the
// cblstk that made it.
func (f CopyFile) Folder() string { return f.install + "/" + strconv.FormatInt(f.server, 10) }

// Backup is the name of the backup that f is a copy of.
func (f CopyFile) Backup() nodeapi.BackupName { return f.base.backup }

// Server is the name that the server had when the copy was made.
func (f CopyFile) Server() string { return f.base.server }

// Copy is an off-site copy of a backup.
type Copy struct {
	CopyFile
	Size int64 // bytes, give or take what encryption adds
}

// madeCopy is a copy that was made once.
type madeCopy struct {
	Copy
	deleted bool // by someone
}

// listCopies returns the copies at storage whose names begin with prefix,
// leaving out files that are none.
func listCopies(ctx context.Context, storage *offsite.Storage, prefix string) ([]Copy, error) {
	files, err := storage.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	var list []Copy
	for _, f := range files {
		if name, err := ParseCopyFile(f.Name); err == nil {
			list = append(list, Copy{CopyFile: name, Size: f.Size})
		}
	}
	return list, nil
}

// storeCopy records that c was made, unless its server is gone.
func storeCopy(ctx context.Context, tx *sql.Tx, c Copy, at time.Time) error {
	return exec(ctx, tx, `INSERT OR REPLACE INTO offsite_copies (server_id, name, size, copied_at)
		SELECT id, ?, ?, ? FROM servers WHERE id = ?`, c.base.String(), c.Size, at.UTC().Format(timeFormat), c.server)
}

// madeCopies returns every copy that was made of server id, newest first.
func (s *Service) madeCopies(ctx context.Context, o offsiteSetup, id int64) ([]madeCopy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, size, deleted FROM offsite_copies WHERE server_id = ? ORDER BY name DESC`, id)
	if err != nil {
		return nil, fmt.Errorf("copies of server %d: %w", id, err)
	}
	defer func() { _ = rows.Close() }()
	var list []madeCopy
	for rows.Next() {
		var name string
		c := madeCopy{Copy: Copy{CopyFile: CopyFile{install: o.install, server: id}}}
		if err := rows.Scan(&name, &c.Size, &c.deleted); err != nil {
			return nil, fmt.Errorf("copies of server %d: %w", id, err)
		}
		if c.base, err = parseCopyName(name); err != nil {
			return nil, fmt.Errorf("copies of server %d: %w", id, err)
		}
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("copies of server %d: %w", id, err)
	}
	return list, nil
}

// planCopies decides which of a server's backups are still to be copied, and
// which copies to delete, given what was copied and how many scheduled copies
// to keep; all are newest first. A backup is copied once: deleting its copy on
// purpose doesn't bring it back, nor does it have an older one sent in its
// place. A scheduled one that wouldn't be kept isn't sent. A scheduled copy is
// deleted once there are keep newer ones.
func planCopies(backups []nodeapi.Backup, made []madeCopy, keep int) (send []nodeapi.Backup, drop []Copy) {
	known := map[nodeapi.BackupName]bool{}
	var scheduled []Copy // that are there
	for _, c := range made {
		known[c.Backup()] = true
		if c.Backup().Kind() == nodeapi.BackupAuto && !c.deleted {
			scheduled = append(scheduled, c.Copy)
		}
	}
	if len(scheduled) > keep {
		drop = scheduled[keep:]
	}
	oldest := oldestKept(backups, made, keep)
	for _, b := range backups {
		if !known[b.Name] && (b.Name.Kind() != nodeapi.BackupAuto || !b.Name.At().Before(oldest)) {
			send = append(send, b)
		}
	}
	return send, drop
}

// oldestKept is when the oldest scheduled backup was made whose copy is among
// the keep newest, counting all that were copied once or still can be. It is
// zero if there are no more than keep.
func oldestKept(backups []nodeapi.Backup, made []madeCopy, keep int) time.Time {
	names := map[nodeapi.BackupName]bool{}
	for _, c := range made {
		names[c.Backup()] = true
	}
	for _, b := range backups {
		names[b.Name] = true
	}
	maps.DeleteFunc(names, func(n nodeapi.BackupName, _ bool) bool { return n.Kind() != nodeapi.BackupAuto })
	if len(names) <= keep {
		return time.Time{}
	}
	return slices.SortedFunc(maps.Keys(names), func(a, b nodeapi.BackupName) int { return b.At().Compare(a.At()) })[keep-1].At()
}

// waitingCopy is a backup that is still to be copied.
type waitingCopy struct {
	server Server
	backup nodeapi.Backup
}

// copier copies backups off-site, one at a time. What it knows is only for the
// goroutine of CopyOffsite.
type copier struct {
	*Service
	failures int                // since something worked
	tried    map[waitingID]bool // what failed: all others come first
	cleaned  offsiteSetup       // where nothing is left of uploads that were cut short
}

type waitingID struct {
	server int64
	backup nodeapi.BackupName
}

func (w waitingCopy) id() waitingID { return waitingID{w.server.ID, w.backup.Name} }

// CopyOffsite copies every finished backup to the storage that is set up, the
// newest first and one at a time, until ctx ends. It looks for new ones every
// minute. After a failure it waits a minute, then longer each time, up to an
// hour. Once it ends, nothing more is read of a copy that is being restored: a
// world that wasn't touched yet stays as it is.
func (s *Service) CopyOffsite(ctx context.Context) {
	defer s.offsite.endRestores()
	c := copier{Service: s, tried: map[waitingID]bool{}}
	for ctx.Err() == nil {
		look, end := s.offsite.begin(ctx)
		wait := c.step(look)
		end()
		select {
		case <-ctx.Done():
		case <-s.offsite.changed:
			c.failures = 0
		case <-time.After(wait):
		}
	}
}

// step copies the next backup and returns how long to wait for the one after it.
func (c *copier) step(ctx context.Context) time.Duration {
	copied, err := c.next(ctx)
	switch {
	case copied:
		c.failures = 0
		return 0
	case err != nil:
		c.failures++
		return min(maxCopyWait, time.Minute<<min(c.failures-1, 6))
	}
	c.failures = 0
	return scheduleEvery
}

// next deletes the copies that are too many, then copies the newest backup that
// waits for it. It has logged what it returns.
func (c *copier) next(ctx context.Context) (copied bool, err error) {
	o, err := readOffsite(ctx, c.db)
	if errors.Is(err, ErrNoOffsite) {
		return false, nil
	}
	if err != nil {
		return false, c.failed(ctx, err)
	}
	storage, err := c.offsite.client.Open(o.target)
	if err != nil {
		return false, c.failed(ctx, err)
	}
	waiting, drop, err := c.look(ctx, o)
	err = c.failed(ctx, errors.Join(err, c.dropAll(ctx, o, storage, drop)))
	if next, ok := c.pick(waiting); ok {
		var copyErr error
		copied, copyErr = c.copy(ctx, o, storage, next)
		err = errors.Join(err, copyErr)
	}
	return copied, err
}

// dropAll deletes the copies in drop, until one can't be.
func (c *copier) dropAll(ctx context.Context, o offsiteSetup, storage *offsite.Storage, drop []Copy) error {
	for _, old := range drop {
		if err := c.dropCopy(ctx, scheduler, o, storage, old); err != nil {
			return err
		}
	}
	return nil
}

// failed logs err, unless it is nil or ctx has ended: what is cut short has not
// failed.
func (c *copier) failed(ctx context.Context, err error, about ...any) error {
	if err != nil && ctx.Err() == nil {
		c.log.Warn("off-site copies", append(about, "err", err)...)
	}
	return err
}

// look returns the backups of all servers that are still to be copied, newest
// first, and the copies that are too many. With an error, it returns what it
// found out.
func (c *copier) look(ctx context.Context, o offsiteSetup) (waiting []waitingCopy, drop []Copy, err error) {
	servers, err := c.Store.Servers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var errs []error
	for _, srv := range servers {
		_, send, old, err := c.copyPlan(ctx, o, srv)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, b := range send {
			waiting = append(waiting, waitingCopy{server: srv, backup: b})
		}
		drop = append(drop, old...)
	}
	slices.SortStableFunc(waiting, func(a, b waitingCopy) int { return b.backup.Name.At().Compare(a.backup.Name.At()) })
	return waiting, drop, errors.Join(errs...)
}

// copyPlan returns the copies that were made of srv, and planCopies for it. Of a
// server whose owner switched copying off, nothing is sent.
func (s *Service) copyPlan(ctx context.Context, o offsiteSetup, srv Server) (made []madeCopy, send []nodeapi.Backup, drop []Copy, err error) {
	made, err = s.madeCopies(ctx, o, srv.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	b, err := s.node.Backups(ctx, srv.ID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("backups of server %d: %w", srv.ID, err)
	}
	send, drop = planCopies(b.List, made, o.keep)
	if !srv.Offsite {
		send = nil
	}
	return made, send, drop, nil
}

// pick returns the first of waiting that hasn't failed yet, so that one that
// can't be copied doesn't keep the others from it. Once all have failed, it
// starts over.
func (c *copier) pick(waiting []waitingCopy) (_ waitingCopy, ok bool) {
	if len(waiting) == 0 {
		return waitingCopy{}, false
	}
	i := slices.IndexFunc(waiting, func(w waitingCopy) bool { return !c.tried[w.id()] })
	if i < 0 {
		clear(c.tried)
		i = 0
	}
	return waiting[i], true
}

// copy copies w to storage, and reports how that went. A backup that is gone by
// now is no failure.
func (c *copier) copy(ctx context.Context, o offsiteSetup, storage *offsite.Storage, w waitingCopy) (copied bool, err error) {
	c.clean(ctx, o, storage)
	err = c.send(ctx, o, storage, w)
	if errors.Is(err, nodeapi.ErrNoBackup) {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	now := c.now()
	c.offsite.copied(err, now)
	c.report(ctx, w.server.ID, err != nil, alert.Message{Event: alert.CopyFailed, At: now})
	if err != nil {
		c.tried[w.id()] = true
		return false, c.failed(ctx, err, "server", w.server.Name, "backup", w.backup.Name, "to", o.target)
	}
	return true, nil
}

// clean deletes what uploads that were cut short have left at storage. If that
// fails, copying goes on, and the next copy tries it again.
func (c *copier) clean(ctx context.Context, o offsiteSetup, storage *offsite.Storage) {
	if c.cleaned.samePlace(o) {
		return
	}
	if err := storage.Clean(ctx, o.install+"/"); err != nil {
		_ = c.failed(ctx, fmt.Errorf("delete what unfinished uploads left: %w", err))
		return
	}
	c.cleaned = o
}

// send copies w to storage and records it.
func (c *copier) send(ctx context.Context, o offsiteSetup, storage *offsite.Storage, w waitingCopy) error {
	r, err := c.node.OpenBackup(ctx, w.server.ID, w.backup.Name)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	made := Copy{
		CopyFile: CopyFile{install: o.install, server: w.server.ID, base: copyName{backup: w.backup.Name, server: w.server.Name}},
		Size:     w.backup.Size,
	}
	if err := storage.Put(ctx, made.String(), r, made.Size, o.passphrase); err != nil {
		return err
	}
	return c.ifStillAt(ctx, o, func(ctx context.Context, tx *sql.Tx) error { return storeCopy(ctx, tx, made, c.now()) })
}

// ifStillAt records with fn, in a transaction, what was done at o's storage,
// unless copies go elsewhere by now. It has been done, so ctx can't end it.
func (s *Service) ifStillAt(ctx context.Context, o offsiteSetup, fn func(context.Context, *sql.Tx) error) error {
	ctx = context.WithoutCancel(ctx)
	return inTx(ctx, s.db, func(tx *sql.Tx) error {
		now, err := readOffsite(ctx, tx)
		if errors.Is(err, ErrNoOffsite) || err == nil && !now.samePlace(o) {
			return nil
		}
		if err != nil {
			return err
		}
		return fn(ctx, tx)
	})
}

// dropCopy deletes the copy c, one of too many, at storage and forgets it.
func (s *Service) dropCopy(ctx context.Context, by Actor, o offsiteSetup, storage *offsite.Storage, c Copy) error {
	if err := storage.Delete(ctx, c.String()); err != nil {
		return fmt.Errorf("delete %s: %w", c, err)
	}
	return s.ifStillAt(ctx, o, func(ctx context.Context, tx *sql.Tx) error {
		if err := exec(ctx, tx, `DELETE FROM offsite_copies WHERE server_id = ? AND name = ?`, c.server, c.base.String()); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, c.server, "copy_delete", c.Backup().String())
	})
}
