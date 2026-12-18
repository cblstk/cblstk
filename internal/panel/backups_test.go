package panel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// backupAt is a backup of kind made at t0 plus minutes (negative: before).
func backupAt(minutes int, kind nodeapi.BackupKind) nodeapi.Backup {
	return nodeapi.Backup{Name: nodeapi.NewBackupName(t0.Add(time.Duration(minutes)*time.Minute), kind), Size: 1}
}

func TestBackupActions(t *testing.T) {
	f := newAccessFixture(t)
	ctx := t.Context()
	owner := accessActors["owner"]
	name := backupAt(-60, nodeapi.BackupManual).Name
	want := nodeapi.Backups{List: []nodeapi.Backup{backupAt(-60, nodeapi.BackupManual)}, Task: nodeapi.TaskBackup}
	f.node.backups = map[int64]nodeapi.Backups{1: want}

	got, err := f.svc.Backups(ctx, accessActors["operator"], 1)
	if err != nil || !slices.Equal(got.List, want.List) || got.Task != want.Task {
		t.Errorf("Backups = %+v, %v; want %+v", got, err, want)
	}
	if err := f.svc.BackUp(ctx, accessActors["operator"], 1); err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.OpenBackup(ctx, owner, 1, name)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r)
	_ = r.Close()
	if string(body) != "backup "+name.String() {
		t.Errorf("OpenBackup read %q, want the node's backup", body)
	}
	if err := f.svc.Restore(ctx, owner, 1, name); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteBackup(ctx, owner, 1, name); err != nil {
		t.Fatal(err)
	}

	wantTasks := []string{"backup 1 manual", "open 1 " + name.String(), "restore 1 " + name.String(), "delete 1 " + name.String()}
	if !slices.Equal(f.node.tasks, wantTasks) {
		t.Errorf("node calls = %q, want %q", f.node.tasks, wantTasks)
	}
	audit := scalar(t, f.db, `SELECT group_concat(user_id || '|' || server_id || '|' || action || '|' || detail, ',')
		FROM (SELECT * FROM audit_log ORDER BY id)`)
	wantAudit := fmt.Sprintf("3|1|backup_create|manual,2|1|backup_download|%[1]s,2|1|backup_restore|%[1]s,2|1|backup_delete|%[1]s", name)
	if audit != wantAudit {
		t.Errorf("audit rows = %q, want %q", audit, wantAudit)
	}
}

// TestBackupActions_NodeRefuses checks that the node's refusal reaches the
// caller as is, so the UI can say why, and that nothing is audited.
func TestBackupActions_NodeRefuses(t *testing.T) {
	f := newAccessFixture(t)
	ctx := t.Context()
	name := backupAt(-60, nodeapi.BackupManual).Name
	f.node.err = fmt.Errorf("restore: %w", nodeapi.ErrRunning)
	actions := map[string]func() error{
		"BackUp":       func() error { return f.svc.BackUp(ctx, CLI, 1) },
		"Restore":      func() error { return f.svc.Restore(ctx, CLI, 1, name) },
		"DeleteBackup": func() error { return f.svc.DeleteBackup(ctx, CLI, 1, name) },
		"OpenBackup": func() error {
			_, err := f.svc.OpenBackup(ctx, CLI, 1, name)
			return err
		},
		"Backups": func() error {
			_, err := f.svc.Backups(ctx, CLI, 1)
			return err
		},
	}
	for what, do := range actions {
		if err := do(); !errors.Is(err, nodeapi.ErrRunning) {
			t.Errorf("%s = %v, want the node's ErrRunning", what, err)
		}
	}
	if n := scalar(t, f.db, `SELECT count(*) FROM audit_log`); n != "0" {
		t.Errorf("%s audit rows after refusals, want 0", n)
	}
}

func TestBackupSchedulePlan(t *testing.T) {
	hour := time.Hour
	auto := func(minutes int) nodeapi.Backup { return backupAt(minutes, nodeapi.BackupAuto) }
	manual := func(minutes int) nodeapi.Backup { return backupAt(minutes, nodeapi.BackupManual) }
	ago := func(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }
	tests := []struct {
		name      string
		schedule  backupSchedule
		backups   nodeapi.Backups
		wantDue   bool
		wantPrune []nodeapi.Backup
	}{
		{name: "off", schedule: backupSchedule{every: 0, keep: 7, lastRun: t0}},
		{
			name: "any interval at all", schedule: backupSchedule{every: time.Nanosecond, keep: 7, lastRun: t0},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-1)}}, wantDue: true,
		},
		{name: "never ran, never backed up", schedule: backupSchedule{every: hour, keep: 7}},
		{name: "ran, never backed up", schedule: backupSchedule{every: hour, keep: 7, lastRun: ago(-200)}, wantDue: true},
		{
			name: "interval passed, ran since", schedule: backupSchedule{every: hour, keep: 7, lastRun: t0},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-61)}}, wantDue: true,
		},
		{
			name: "exactly the interval", schedule: backupSchedule{every: hour, keep: 7, lastRun: t0},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-60)}}, wantDue: true,
		},
		{
			name: "within the interval", schedule: backupSchedule{every: hour, keep: 7, lastRun: t0},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-59)}},
		},
		{
			name: "not run since the last one", schedule: backupSchedule{every: hour, keep: 7, lastRun: ago(-121)},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-120)}},
		},
		{
			name: "stopped right as it was backed up", schedule: backupSchedule{every: hour, keep: 7, lastRun: ago(-120)},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-120)}},
		},
		{
			name: "a manual backup does not reset the schedule", schedule: backupSchedule{every: hour, keep: 7, lastRun: t0},
			backups: nodeapi.Backups{List: []nodeapi.Backup{manual(-5), auto(-61)}}, wantDue: true,
		},
		{
			name: "prunes the oldest scheduled ones beyond keep", schedule: backupSchedule{every: hour, keep: 2, lastRun: ago(-200)},
			backups:   nodeapi.Backups{List: []nodeapi.Backup{auto(-10), manual(-20), auto(-30), auto(-40), manual(-50), auto(-60)}},
			wantPrune: []nodeapi.Backup{auto(-40), auto(-60)},
		},
		{
			name: "prunes with the schedule off", schedule: backupSchedule{every: 0, keep: 1},
			backups:   nodeapi.Backups{List: []nodeapi.Backup{auto(-10), auto(-30)}},
			wantPrune: []nodeapi.Backup{auto(-30)},
		},
		{
			name: "nothing while a task runs", schedule: backupSchedule{every: hour, keep: 1, lastRun: t0},
			backups: nodeapi.Backups{List: []nodeapi.Backup{auto(-100), auto(-200)}, Task: nodeapi.TaskRestore},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			due, prune := tt.schedule.plan(tt.backups, t0)
			var want []nodeapi.BackupName
			for _, b := range tt.wantPrune {
				want = append(want, b.Name)
			}
			if due != tt.wantDue || !slices.Equal(prune, want) {
				t.Errorf("plan = %t, %v; want %t, %v", due, prune, tt.wantDue, want)
			}
		})
	}
}

// seedSchedule gives server 1 (demo) a backup every hour, keeping 1, and a
// run that ended 30 minutes before t0; server 2 (another) has no schedule
// and has never run.
const seedSchedule = `UPDATE servers SET backup_every_h = 1, backup_keep = 1 WHERE id = 1;
	INSERT INTO usage (server_id, started_at, stopped_at, mem_limit_mb)
	VALUES (1, '2026-12-09T08:00:00.000Z', '2026-12-09T09:30:00.000Z', 2048)`

func TestScheduledBackups(t *testing.T) {
	f := newFixture(t, seedDemo, seedOther, seedSchedule)
	f.svc.now = func() time.Time { return t0 }
	old, older := backupAt(-120, nodeapi.BackupAuto), backupAt(-180, nodeapi.BackupAuto)
	f.node.backups = map[int64]nodeapi.Backups{
		1: {List: []nodeapi.Backup{old, older, backupAt(-240, nodeapi.BackupManual)}},
		2: {List: []nodeapi.Backup{backupAt(-300, nodeapi.BackupManual)}},
	}

	f.svc.runSchedule(t.Context())

	want := []string{"backup 1 auto", "delete 1 " + older.Name.String()}
	if !slices.Equal(f.node.tasks, want) {
		t.Errorf("node calls = %q, want %q", f.node.tasks, want)
	}
	audit := scalar(t, f.db, `SELECT group_concat(coalesce(user_id, 'none') || '|' || server_id || '|' || action || '|' || detail, ',')
		FROM (SELECT * FROM audit_log ORDER BY id)`)
	if wantAudit := "none|1|backup_create|auto,none|1|backup_delete|" + older.Name.String(); audit != wantAudit {
		t.Errorf("audit rows = %q, want %q", audit, wantAudit)
	}
}

// TestScheduledBackups_Running checks that a server that runs now is due
// once the interval has passed, whatever its last stop.
func TestScheduledBackups_Running(t *testing.T) {
	live := []nodeapi.Status{{ServerID: 1, State: nodeapi.StateRunning}} // or reconcile closes its run
	f := newFixtureOn(t, live, seedDemo, seedSchedule, `INSERT INTO usage (server_id, started_at, mem_limit_mb)
		VALUES (1, '2026-12-09T09:40:00.000Z', 2048)`)
	f.svc.now = func() time.Time { return t0 }
	f.node.backups = map[int64]nodeapi.Backups{1: {List: []nodeapi.Backup{backupAt(-15, nodeapi.BackupAuto)}}}
	f.svc.runSchedule(t.Context())
	if len(f.node.tasks) != 0 {
		t.Fatalf("node calls = %q within the interval, want none", f.node.tasks)
	}
	f.svc.now = func() time.Time { return t0.Add(45 * time.Minute) }
	f.svc.runSchedule(t.Context())
	if want := []string{"backup 1 auto"}; !slices.Equal(f.node.tasks, want) {
		t.Errorf("node calls = %q, want %q", f.node.tasks, want)
	}
}

// TestScheduledBackups_NodeFails checks that a node that fails is logged,
// not audited, and does not stop the other servers' schedules.
func TestScheduledBackups_NodeFails(t *testing.T) {
	f := newFixture(t, seedDemo, seedSchedule)
	f.svc.now = func() time.Time { return t0 }
	f.node.err = errors.New("node down")
	f.svc.runSchedule(t.Context())
	if !strings.Contains(f.logs.String(), "scheduled backups") || !strings.Contains(f.logs.String(), "node down") {
		t.Errorf("logs = %q, want the failure", f.logs.String())
	}
	if n := scalar(t, f.db, `SELECT count(*) FROM audit_log`); n != "0" {
		t.Errorf("%s audit rows, want 0", n)
	}
}

// TestSchedule checks that Schedule runs at once, then until ctx ends.
func TestSchedule(t *testing.T) {
	f := newFixture(t, seedDemo, seedSchedule)
	f.svc.now = func() time.Time { return t0 }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.svc.Schedule(ctx)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.node.mu.Lock()
		n := len(f.node.tasks)
		f.node.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Schedule did not run at once")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Schedule did not return when ctx ended")
	}
}

// TestScheduledBackups_Shutdown checks that a run cut short by shutdown
// logs nothing: it is no failure.
func TestScheduledBackups_Shutdown(t *testing.T) {
	f := newFixture(t, seedDemo, seedSchedule)
	f.svc.now = func() time.Time { return t0 }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.svc.runSchedule(ctx)
	if strings.Contains(f.logs.String(), "scheduled backups") {
		t.Errorf("logs = %q, want nothing", f.logs.String())
	}
}
