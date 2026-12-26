package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// scheduleEvery is how often the panel checks the backup schedules.
const scheduleEvery = time.Minute

// scheduler is who makes scheduled backups and prunes them: like CLI, its
// audit rows have no user. It is never handed to a permission check.
var scheduler = Actor{Admin: true}

// Backups returns server id's backups, newest first, the task the node runs
// for it, and its last failure. by needs operator or better.
func (s *Service) Backups(ctx context.Context, by Actor, id int64) (nodeapi.Backups, error) {
	if _, err := s.allowed(ctx, by, id, RoleOperator); err != nil {
		return nodeapi.Backups{}, err
	}
	b, err := s.node.Backups(ctx, id)
	if err != nil {
		return nodeapi.Backups{}, fmt.Errorf("backups of server %d: %w", id, err)
	}
	return b, nil
}

// BackUp starts a manual backup of server id. by needs operator or better.
func (s *Service) BackUp(ctx context.Context, by Actor, id int64) error {
	srv, err := s.allowed(ctx, by, id, RoleOperator)
	if err != nil {
		return err
	}
	return s.backUp(ctx, by, srv, nodeapi.BackupManual)
}

// backUp starts a backup of srv, of kind, for by, and audits it.
func (s *Service) backUp(ctx context.Context, by Actor, srv Server, kind nodeapi.BackupKind) error {
	if err := s.node.Backup(ctx, srv.spec(), kind); err != nil {
		return fmt.Errorf("back up server %d: %w", srv.ID, err)
	}
	s.audit(ctx, by, srv.ID, "backup_create", kind.String())
	return nil
}

// OpenBackup opens server id's backup name, to download it. A backup holds
// everything in the server's directory, secrets included, so by needs
// owner or better.
func (s *Service) OpenBackup(ctx context.Context, by Actor, id int64, name nodeapi.BackupName) (io.ReadCloser, error) {
	if _, err := s.allowed(ctx, by, id, RoleOwner); err != nil {
		return nil, err
	}
	r, err := s.node.OpenBackup(ctx, id, name)
	if err != nil {
		return nil, fmt.Errorf("open backup %s of server %d: %w", name, id, err)
	}
	s.audit(ctx, by, id, "backup_download", name.String())
	return r, nil
}

// Restore starts replacing server id's world with its backup name. The node
// refuses a server that is not stopped. by needs owner or better.
func (s *Service) Restore(ctx context.Context, by Actor, id int64, name nodeapi.BackupName) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	if err := s.node.RestoreBackup(ctx, srv.spec(), name); err != nil {
		return fmt.Errorf("restore server %d from %s: %w", id, name, err)
	}
	s.audit(ctx, by, id, "backup_restore", name.String())
	return nil
}

// DeleteBackup deletes server id's backup name. by needs owner or better.
func (s *Service) DeleteBackup(ctx context.Context, by Actor, id int64, name nodeapi.BackupName) error {
	if _, err := s.allowed(ctx, by, id, RoleOwner); err != nil {
		return err
	}
	return s.deleteBackup(ctx, by, id, name)
}

// deleteBackup deletes server id's backup name for by, and audits it.
func (s *Service) deleteBackup(ctx context.Context, by Actor, id int64, name nodeapi.BackupName) error {
	if err := s.node.DeleteBackup(ctx, id, name); err != nil {
		return fmt.Errorf("delete backup %s of server %d: %w", name, id, err)
	}
	s.audit(ctx, by, id, "backup_delete", name.String())
	return nil
}

// Schedule runs the backup schedules at once, then every minute, until
// ctx ends.
func (s *Service) Schedule(ctx context.Context) {
	ticker := time.NewTicker(scheduleEvery)
	defer ticker.Stop()
	for {
		s.runSchedule(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// runSchedule backs up every server that is due and prunes its scheduled
// backups beyond its keep. A failure is logged, and the server is tried
// again on the next run.
func (s *Service) runSchedule(ctx context.Context) {
	now := s.now()
	list, err := s.Servers(ctx, CLI)
	if err != nil {
		s.scheduleFailed(ctx, err)
		return
	}
	runs, err := s.lastRuns(ctx, now)
	if err != nil {
		s.scheduleFailed(ctx, err)
		return
	}
	for _, srv := range list {
		sc := backupSchedule{every: time.Duration(srv.Settings.BackupEveryH) * time.Hour, keep: srv.Settings.BackupKeep, lastRun: runs[srv.ID]}
		if err := s.scheduleOne(ctx, srv, sc, now); err != nil {
			s.scheduleFailed(ctx, err, "server_id", srv.ID)
		}
	}
}

// scheduleFailed logs why a run of the schedule failed, for the server
// that server's log attributes name, or for every server without them,
// unless ctx has ended: a run that shutdown cuts short has not failed.
func (s *Service) scheduleFailed(ctx context.Context, err error, server ...any) {
	if ctx.Err() == nil {
		s.log.Warn("scheduled backups", append(server, "err", err)...)
	}
}

// scheduleOne does what sc's plan says for srv at now, and reports how its
// last scheduled backup went.
func (s *Service) scheduleOne(ctx context.Context, srv Server, sc backupSchedule, now time.Time) error {
	b, err := s.node.Backups(ctx, srv.ID)
	if err != nil {
		return err
	}
	s.reportBackup(ctx, srv.ID, b.Last)
	due, prune := sc.plan(b, now)
	var errs []error
	if due {
		errs = append(errs, s.backUp(ctx, scheduler, srv, nodeapi.BackupAuto))
	}
	for _, name := range prune {
		errs = append(errs, s.deleteBackup(ctx, scheduler, srv.ID, name))
	}
	return errors.Join(errs...)
}

// lastRuns returns when each server that has ever run last ran: now for
// one that runs, else when its last run ended.
func (s *Service) lastRuns(ctx context.Context, now time.Time) (map[int64]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT server_id, max(stopped_at IS NULL), max(stopped_at)
		FROM usage GROUP BY server_id`)
	if err != nil {
		return nil, fmt.Errorf("last runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	runs := map[int64]time.Time{}
	for rows.Next() {
		var id int64
		var open bool
		var stopped sql.NullString
		if err := rows.Scan(&id, &open, &stopped); err != nil {
			return nil, fmt.Errorf("last runs: %w", err)
		}
		runs[id] = now
		if !open {
			if runs[id], err = time.Parse(time.RFC3339, stopped.String); err != nil {
				return nil, fmt.Errorf("last run of server %d: %w", id, err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("last runs: %w", err)
	}
	return runs, nil
}

// backupSchedule is one server's backup settings, and when it last ran.
type backupSchedule struct {
	every   time.Duration // between scheduled backups; 0 for none
	keep    int           // how many scheduled backups to keep
	lastRun time.Time     // now while it runs; zero if it never ran
}

// plan decides, from the node's backups b of the server at now, whether a
// scheduled backup is due, and which scheduled backups to delete: the
// oldest beyond keep, schedule or not. Manual backups are never deleted.
// A backup is due when the newest scheduled one is at least every old
// and the server has run since it was made. While the node runs a task
// for the server, nothing is done.
func (sc backupSchedule) plan(b nodeapi.Backups, now time.Time) (due bool, prune []nodeapi.BackupName) {
	if b.Task != nodeapi.TaskNone {
		return false, nil
	}
	var autos []nodeapi.BackupName // newest first, as the node lists them
	for _, backup := range b.List {
		if backup.Name.Kind() == nodeapi.BackupAuto {
			autos = append(autos, backup.Name)
		}
	}
	var last time.Time
	if len(autos) > 0 {
		last = autos[0].At()
	}
	due = sc.every > 0 && now.Sub(last) >= sc.every && sc.lastRun.After(last)
	return due, autos[min(sc.keep, len(autos)):]
}
