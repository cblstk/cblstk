package node

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

const (
	saveOffLine = "[00:00:01] [Server thread/INFO]: Automatic saving is now disabled\n"
	savedLine   = "[00:00:02] [Server thread/INFO]: Saved the game\n"
)

// saveWorld plays a server's part in a live backup's save: it answers
// save-off, then logs that save-all flush saved the world.
func saveWorld(t *testing.T, inst *fakeInstance) {
	t.Helper()
	waitSent(t, inst, "save-off")
	inst.emit(saveOffLine)
	waitSent(t, inst, "save-off", "save-all flush")
	inst.emit(savedLine)
}

// The fake runner's worlds: Pack writes r.world, Restore keeps what it
// read, and Remove what it was asked for. All wait for r.hold to close, when
// it is set.

func (r *fakeRunner) Pack(ctx context.Context, s runner.Spec, w io.Writer) error {
	r.mu.Lock()
	r.packs = append(r.packs, s)
	world, err, hold := r.world, r.packErr, r.hold
	r.mu.Unlock()
	if err := waitHold(ctx, hold); err != nil {
		return err
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, world)
	return err
}

func (r *fakeRunner) Restore(ctx context.Context, s runner.Spec, backup io.Reader) error {
	r.mu.Lock()
	r.begun++
	hold := r.hold
	r.mu.Unlock()
	if err := waitHold(ctx, hold); err != nil {
		return err
	}
	data, err := io.ReadAll(backup)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.restores = append(r.restores, s)
	r.restored = string(data)
	return err
}

// waitHold waits for hold to close, unless it is nil, or for ctx to end.
func waitHold(ctx context.Context, hold <-chan struct{}) error {
	if hold == nil {
		return nil
	}
	select {
	case <-hold:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Remove returns r.err, as Start does, and leaves s.Dir alone, as the
// systemd runner does.
func (r *fakeRunner) Remove(ctx context.Context, s runner.Spec) error {
	r.mu.Lock()
	hold := r.hold
	r.mu.Unlock()
	if err := waitHold(ctx, hold); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removes = append(r.removes, s)
	return r.err
}

func (r *fakeRunner) setWorld(world string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.world, r.packErr = world, err
}

// holdWorlds makes Pack, Restore and Remove wait until the returned func is called.
func (r *fakeRunner) holdWorlds() (release func()) {
	hold := make(chan struct{})
	r.mu.Lock()
	r.hold = hold
	r.mu.Unlock()
	return func() { close(hold) }
}

func (r *fakeRunner) packCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.packs)
}

func (f *fakeInstance) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

// backups returns server id's backups.
func backups(t *testing.T, n *Local, id int64) nodeapi.Backups {
	t.Helper()
	b, err := n.Backups(t.Context(), id)
	if err != nil {
		t.Fatalf("Backups: %v", err)
	}
	return b
}

// waitTask waits until server id has no task, and returns its backups.
func waitTask(t *testing.T, n *Local, id int64) nodeapi.Backups {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b := backups(t, n, id)
		if b.Task == nodeapi.TaskNone {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("server %d still has task %q", id, b.Task)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitSent waits until inst was sent want, in order, and nothing else.
func waitSent(t *testing.T, inst *fakeInstance, want ...string) {
	t.Helper()
	waitCommands(t, inst, want, slices.Equal[[]string])
}

// waitSentFirst waits until inst was sent want, in order, and maybe more.
func waitSentFirst(t *testing.T, inst *fakeInstance, want ...string) {
	t.Helper()
	waitCommands(t, inst, want, func(got, want []string) bool {
		return len(got) >= len(want) && slices.Equal(got[:len(want)], want)
	})
}

// waitCommands waits until match(the commands inst was sent, want).
func waitCommands(t *testing.T, inst *fakeInstance, want []string, match func(got, want []string) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !match(inst.sent(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("commands = %q, want %q", inst.sent(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// files returns the names in dir, which may not exist.
func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestBackupOfAStoppedServer(t *testing.T) {
	n, r, _ := newTestNode(t)
	r.setWorld("the world", nil)
	before := time.Now().UTC().Truncate(time.Second)

	if err := n.Backup(t.Context(), testServer(1), nodeapi.BackupManual); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	b := waitTask(t, n, 1)
	if len(b.List) != 1 || b.List[0].Size != int64(len("the world")) || b.List[0].Name.Kind() != nodeapi.BackupManual {
		t.Fatalf("backups = %+v, want one manual backup of 9 bytes", b.List)
	}
	if at := b.List[0].Name.At(); at.Before(before) || at.After(time.Now()) {
		t.Errorf("backup made at %v, want about now", at)
	}
	if b.Last.Failed {
		t.Errorf("last task = %+v, want no failure", b.Last)
	}
	path := filepath.Join(n.cfg.backups, "1", b.List[0].Name.String()+".tar.gz")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "the world" {
		t.Errorf("the backup file: %q, %v", data, err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v; want mode %v", p, info.Mode(), err, want)
		}
	}
	if got := r.packs[0]; got.ID != 1 || got.Dir != "/srv/mc" || got.Port != 25565 {
		t.Errorf("Pack got spec %+v, want the server's", got)
	}
	if inst := r.insts; len(inst) != 0 {
		t.Error("a backup of a stopped server started it")
	}
}

func TestLiveBackupSavesTheWorldFirst(t *testing.T) {
	n, r, events := newTestNode(t)
	r.setWorld("live world", nil)
	inst := startRunning(t, n, r, events, 2)

	if err := n.Backup(t.Context(), testServer(2), nodeapi.BackupAuto); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	waitSent(t, inst, "save-off")
	// A save line that came before the answer to save-off must not count;
	// a line split across two chunks must.
	inst.emit(savedLine)
	inst.emit(saveOffLine)
	waitSent(t, inst, "save-off", "save-all flush")
	if r.packCount() != 0 {
		t.Fatal("packed before the world was saved")
	}
	inst.emit(savedLine[:30])
	inst.emit(savedLine[30:])
	b := waitTask(t, n, 2)
	waitSent(t, inst, "save-off", "save-all flush", "save-on")
	if len(b.List) != 1 || b.List[0].Name.Kind() != nodeapi.BackupAuto || b.Last.Failed {
		t.Fatalf("backups = %+v, want one auto backup and no failure", b)
	}
	if data, err := os.ReadFile(n.backupPath(2, b.List[0].Name)); err != nil || string(data) != "live world" {
		t.Errorf("the backup holds %q, %v; want the world", data, err)
	}
	wantState(t, n, 2, nodeapi.StateRunning)
}

func TestLiveBackupFailsWhenTheWorldIsNotSaved(t *testing.T) {
	tests := []struct {
		name     string
		answer   func(inst *fakeInstance)
		wantSent []string
	}{
		{
			// A line the server logged before it read save-off, still on
			// its way to the node: that save was not the backup's.
			name:     "a save from before save-off",
			answer:   func(inst *fakeInstance) { inst.emit(savedLine) },
			wantSent: []string{"save-off", "save-on"},
		},
		{
			name: "save-off answered, the world never saved",
			answer: func(inst *fakeInstance) {
				inst.emit(saveOffLine)
				waitSent(t, inst, "save-off", "save-all flush")
			},
			wantSent: []string{"save-off", "save-all flush", "save-on"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: noPing, saveTimeout: 50 * time.Millisecond})
			r.setWorld("live world", nil)
			inst := startRunning(t, n, r, events, 3)

			if err := n.Backup(t.Context(), testServer(3), nodeapi.BackupManual); err != nil {
				t.Fatalf("Backup: %v", err)
			}
			waitSentFirst(t, inst, "save-off")
			tt.answer(inst)

			b := waitTask(t, n, 3)
			if len(b.List) != 0 || b.Last.Task != nodeapi.TaskBackup || !b.Last.Failed || b.Last.At.IsZero() {
				t.Errorf("backups = %+v, want no backup and the failure", b)
			}
			waitSent(t, inst, tt.wantSent...)
			if r.packCount() != 0 {
				t.Error("packed a world that was not saved")
			}
			if got := files(t, filepath.Join(n.cfg.backups, "3")); len(got) != 0 {
				t.Errorf("files after the failure: %q, want none", got)
			}
		})
	}
}

func TestLiveBackupLogsAFailedSaveOn(t *testing.T) {
	var logged bytes.Buffer
	n, r, events := newTestNodeWith(t, config{numCPU: 1, ping: noPing, log: slog.New(slog.NewTextHandler(&logged, nil))})
	r.setWorld("live world", nil)
	inst := startRunning(t, n, r, events, 3)
	release := r.holdWorlds()
	if err := n.Backup(t.Context(), testServer(3), nodeapi.BackupManual); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	saveWorld(t, inst)
	inst.mu.Lock()
	inst.failWith = errors.New("broken pipe") // while the world is packed
	inst.mu.Unlock()
	release()

	if b := waitTask(t, n, 3); len(b.List) != 1 {
		t.Errorf("backups = %+v, want the backup: the world was saved", b)
	}
	if !strings.Contains(logged.String(), "save-on") || !strings.Contains(logged.String(), "broken pipe") {
		t.Errorf("log = %q, want the failed save-on and its cause", logged.String())
	}
}

func TestBackupFailuresLeaveNoFile(t *testing.T) {
	tests := []struct {
		name    string
		cfg     config
		packErr error
	}{
		{name: "the pack fails", cfg: config{}, packErr: errors.New("disk on fire")},
		{name: "over the size cap", cfg: config{backupMax: 5}},
		{name: "under the free-space floor", cfg: config{minFree: 1 << 30, free: func(string) (uint64, error) { return 1<<30 - 1, nil }}},
		{name: "free space unknown", cfg: config{minFree: 1, free: func(string) (uint64, error) { return 0, errors.New("statfs") }}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.numCPU, tt.cfg.ping = 1, noPing
			n, r, _ := newTestNodeWith(t, tt.cfg)
			r.setWorld("six b.", tt.packErr)

			if err := n.Backup(t.Context(), testServer(4), nodeapi.BackupManual); err != nil {
				t.Fatalf("Backup: %v", err)
			}

			b := waitTask(t, n, 4)
			if len(b.List) != 0 || b.Last.Task != nodeapi.TaskBackup || !b.Last.Failed || b.Last.At.IsZero() {
				t.Errorf("backups = %+v, want none and the failure", b)
			}
			if got := files(t, filepath.Join(n.cfg.backups, "4")); len(got) != 0 {
				t.Errorf("files after the failure: %q, want none", got)
			}
		})
	}
}

func TestBackupAtTheSizeCap(t *testing.T) {
	n, r, _ := newTestNodeWith(t, config{numCPU: 1, ping: noPing, backupMax: 6})
	r.setWorld("six b.", nil)

	if err := n.Backup(t.Context(), testServer(4), nodeapi.BackupManual); err != nil {
		t.Fatalf("Backup: %v", err)
	}

	if b := waitTask(t, n, 4); len(b.List) != 1 {
		t.Errorf("backups = %+v, want the one of exactly the cap", b)
	}
}

func TestASuccessReplacesTheLastFailure(t *testing.T) {
	var logged bytes.Buffer
	n, r, _ := newTestNodeWith(t, config{numCPU: 1, ping: noPing, log: slog.New(slog.NewTextHandler(&logged, nil))})
	r.setWorld("", errors.New("disk on fire"))
	if err := n.Backup(t.Context(), testServer(5), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	if b := waitTask(t, n, 5); !b.Last.Failed {
		t.Fatal("no failure recorded")
	}
	if !strings.Contains(logged.String(), `msg="server task failed" server=5 task=backup err="disk on fire"`) {
		t.Fatalf("log = %q, want the failure with its cause", logged.String())
	}
	r.setWorld("world", nil) // the failure left no file, so the name is free

	if err := n.Backup(t.Context(), testServer(5), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}

	b := waitTask(t, n, 5)
	if len(b.List) != 1 {
		t.Fatalf("backups = %+v, want one", b.List)
	}
	if b.Last.Task != nodeapi.TaskBackup || b.Last.Backup != b.List[0].Name || b.Last.Failed {
		t.Errorf("last task = %+v, want the backup %s, done", b.Last, b.List[0].Name)
	}
	if got := strings.Count(logged.String(), "server task failed"); got != 1 {
		t.Errorf("%d failures logged, want only the first backup's: %q", got, logged.String())
	}
}

func TestATaskKeepsTheServerBusy(t *testing.T) {
	n, r, _ := newTestNode(t)
	r.setWorld("world", nil)
	release := r.holdWorlds()
	if err := n.Backup(t.Context(), testServer(6), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}

	if err := n.Backup(t.Context(), testServer(6), nodeapi.BackupManual); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a second Backup = %v, want ErrBusy", err)
	}
	if err := n.StartServer(t.Context(), testServer(6)); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("StartServer = %v, want ErrBusy", err)
	}
	list, _ := n.ListServers(t.Context())
	if len(list) != 1 || list[0].Task != nodeapi.TaskBackup {
		t.Errorf("ListServers = %+v, want server 6 with its backup task", list)
	}
	if b := backups(t, n, 6); b.Task != nodeapi.TaskBackup {
		t.Errorf("Backups task = %q, want backup", b.Task)
	}
	release()
	waitTask(t, n, 6)
	if err := n.StartServer(t.Context(), testServer(6)); err != nil {
		t.Errorf("StartServer after the task: %v", err)
	}
}

func TestALiveBackupHoldsOffAStop(t *testing.T) {
	// A stopping server saves its world while the backup reads it.
	n, r, events := newTestNode(t)
	r.setWorld("world", nil)
	inst := startRunning(t, n, r, events, 7)
	release := r.holdWorlds()
	if err := n.Backup(t.Context(), testServer(7), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	saveWorld(t, inst)

	if err := n.StopServer(t.Context(), 7); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("StopServer = %v, want ErrBusy", err)
	}
	release()
	waitTask(t, n, 7)
	if err := n.StopServer(t.Context(), 7); err != nil {
		t.Errorf("StopServer after the backup: %v", err)
	}
}

func TestBackupRefusesAServerStartingOrStopping(t *testing.T) {
	n, r, events := newTestNode(t)
	if err := n.StartServer(t.Context(), testServer(8)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 8, nodeapi.StateStopped, nodeapi.StateStarting)

	if err := n.Backup(t.Context(), testServer(8), nodeapi.BackupManual); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("Backup while starting = %v, want ErrBusy", err)
	}
	if err := n.StopServer(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	if err := n.Backup(t.Context(), testServer(8), nodeapi.BackupManual); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("Backup while stopping = %v, want ErrBusy", err)
	}
	if r.packCount() != 0 {
		t.Error("packed a server that was starting or stopping")
	}
}

func TestBackupRefusesAnUnknownKindAndAClosedNode(t *testing.T) {
	n, _, _ := newTestNode(t)
	if err := n.Backup(t.Context(), testServer(9), nodeapi.BackupKind(0)); err == nil {
		t.Error("Backup of kind 0: no error")
	}
	if err := n.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := n.Backup(t.Context(), testServer(9), nodeapi.BackupManual); !errors.Is(err, ErrClosed) {
		t.Errorf("Backup after Shutdown = %v, want ErrClosed", err)
	}
}

// startOnly is a runner that can't pack or restore a world.
type startOnly struct{ runner.Runner }

func TestBackupNeedsARunnerWithWorlds(t *testing.T) {
	n, err := open(t.Context(), startOnly{&fakeRunner{}}, config{numCPU: 1, ping: noPing, backups: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Backup(t.Context(), testServer(1), nodeapi.BackupManual); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Backup = %v, want ErrUnsupported", err)
	}
	if err := n.RestoreBackup(t.Context(), testServer(1), nodeapi.NewBackupName(time.Now(), nodeapi.BackupManual)); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("RestoreBackup = %v, want ErrUnsupported", err)
	}
}

// backUp makes one backup of server id holding world, and returns its
// name.
func backUp(t *testing.T, n *Local, r *fakeRunner, id int64, world string) nodeapi.BackupName {
	t.Helper()
	r.setWorld(world, nil)
	if err := n.Backup(t.Context(), testServer(id), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	b := waitTask(t, n, id)
	if len(b.List) == 0 {
		t.Fatalf("no backup: %+v", b)
	}
	return b.List[0].Name
}

func TestRestoreBackup(t *testing.T) {
	n, r, events := newTestNode(t)
	name := backUp(t, n, r, 10, "backed up")
	before := time.Now()

	if err := n.RestoreBackup(t.Context(), testServer(10), name); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}

	if b := waitTask(t, n, 10); b.Last.Task != nodeapi.TaskRestore || b.Last.Backup != name || b.Last.Failed || b.Last.At.Before(before) {
		t.Errorf("last task = %+v, want the restore from %s, done just now", b.Last, name)
	}
	r.mu.Lock()
	restored, specs := r.restored, slices.Clone(r.restores)
	r.mu.Unlock()
	if restored != "backed up" || len(specs) != 1 || specs[0].ID != 10 || specs[0].Dir != "/srv/mc" {
		t.Errorf("restored %q with %+v, want the backup with the server's spec", restored, specs)
	}
	// A crashed server can be restored too.
	inst := startRunning(t, n, r, events, 10)
	inst.exit(1, nil)
	wantEvent(t, events, 10, nodeapi.StateRunning, nodeapi.StateCrashed)
	if err := n.RestoreBackup(t.Context(), testServer(10), name); err != nil {
		t.Errorf("RestoreBackup of a crashed server: %v", err)
	}
	waitTask(t, n, 10)
}

func TestRestoreBackupRefuses(t *testing.T) {
	n, r, events := newTestNode(t)
	name := backUp(t, n, r, 11, "backed up")
	missing := nodeapi.NewBackupName(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), nodeapi.BackupManual)

	if err := n.RestoreBackup(t.Context(), testServer(11), missing); !errors.Is(err, nodeapi.ErrNoBackup) {
		t.Errorf("RestoreBackup of a missing backup = %v, want ErrNoBackup", err)
	}
	if err := n.StartServer(t.Context(), testServer(11)); err != nil {
		t.Fatal(err)
	}
	wantEvent(t, events, 11, nodeapi.StateStopped, nodeapi.StateStarting)
	if err := n.RestoreBackup(t.Context(), testServer(11), name); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("RestoreBackup while starting = %v, want ErrBusy", err)
	}
	r.last().emit(doneLine)
	wantEvent(t, events, 11, nodeapi.StateStarting, nodeapi.StateRunning)
	if err := n.RestoreBackup(t.Context(), testServer(11), name); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("RestoreBackup while running = %v, want ErrRunning", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.restores) != 0 {
		t.Error("restored a world it should have refused")
	}
}

func TestBackupsListsNewestFirstAndOnlyBackups(t *testing.T) {
	n, _, _ := newTestNode(t)
	dir := filepath.Join(n.cfg.backups, "12")
	if err := os.MkdirAll(filepath.Join(dir, "20261201T000000Z-auto.tar.gz"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"20261214T100000Z-manual.tar.gz":    "older",
		"20261215T100000Z-auto.tar.gz":      "newest",
		"20261213T100000Z-auto.tar.gz":      "oldest",
		"20261216T100000Z-auto.tar.gz.part": "half",
		"notes.txt":                         "not a backup",
		"20261216T100000Z-weekly.tar.gz":    "not a kind",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	b := backups(t, n, 12)

	var got []string
	for _, bk := range b.List {
		got = append(got, bk.Name.String())
	}
	want := []string{"20261215T100000Z-auto", "20261214T100000Z-manual", "20261213T100000Z-auto"}
	if !slices.Equal(got, want) {
		t.Errorf("backups = %q, want %q", got, want)
	}
	if b.List[0].Size != int64(len("newest")) {
		t.Errorf("size = %d, want %d", b.List[0].Size, len("newest"))
	}
	if empty := backups(t, n, 13); len(empty.List) != 0 || empty.Task != nodeapi.TaskNone {
		t.Errorf("a server with no backups: %+v", empty)
	}
}

func TestOpenAndDeleteBackup(t *testing.T) {
	n, r, _ := newTestNode(t)
	name := backUp(t, n, r, 14, "backed up")

	f, err := n.OpenBackup(t.Context(), 14, name)
	if err != nil {
		t.Fatalf("OpenBackup: %v", err)
	}
	data, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(data) != "backed up" {
		t.Errorf("OpenBackup read %q, %v", data, err)
	}
	if err := n.DeleteBackup(t.Context(), 14, name); err != nil {
		t.Fatalf("DeleteBackup: %v", err)
	}
	if b := backups(t, n, 14); len(b.List) != 0 {
		t.Errorf("backups after the delete: %+v", b.List)
	}
	if _, err := n.OpenBackup(t.Context(), 14, name); !errors.Is(err, nodeapi.ErrNoBackup) {
		t.Errorf("OpenBackup of a deleted backup = %v, want ErrNoBackup", err)
	}
	if err := n.DeleteBackup(t.Context(), 14, name); !errors.Is(err, nodeapi.ErrNoBackup) {
		t.Errorf("DeleteBackup again = %v, want ErrNoBackup", err)
	}
	// Server 15 has no backup of that name, whoever has one.
	if _, err := n.OpenBackup(t.Context(), 15, name); !errors.Is(err, nodeapi.ErrNoBackup) {
		t.Errorf("OpenBackup of another server's backup = %v, want ErrNoBackup", err)
	}
}

func TestOpenRemovesLeftoverPartFiles(t *testing.T) {
	dir := t.TempDir()
	server := filepath.Join(dir, "16")
	if err := os.MkdirAll(server, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261215T100000Z-auto.tar.gz.part", "20261215T090000Z-auto.tar.gz"} {
		if err := os.WriteFile(filepath.Join(server, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := open(t.Context(), &fakeRunner{}, config{numCPU: 1, ping: noPing, backups: dir}); err != nil {
		t.Fatal(err)
	}

	if got := files(t, server); !slices.Equal(got, []string{"20261215T090000Z-auto.tar.gz"}) {
		t.Errorf("files = %q, want the part file gone and the backup kept", got)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("backups directory: %v, %v; want mode 0700", info.Mode(), err)
	}
}

func TestShutdownEndsALiveBackupBeforeItStopsTheServer(t *testing.T) {
	n, r, events := newTestNode(t)
	r.setWorld("world", nil)
	inst := startRunning(t, n, r, events, 17)
	r.holdWorlds() // never released: the shutdown ends the backup
	if err := n.Backup(t.Context(), testServer(17), nodeapi.BackupManual); err != nil {
		t.Fatal(err)
	}
	saveWorld(t, inst)

	done := make(chan error, 1)
	go func() { done <- n.Shutdown(t.Context()) }()

	select {
	case <-inst.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the server was not stopped")
	}
	if got := inst.sent(); !slices.Equal(got, []string{"save-off", "save-all flush", "save-on"}) {
		t.Errorf("commands when the stop came = %q, want save-on before it", got)
	}
	inst.exit(0, nil)
	if err := <-done; err != nil {
		t.Errorf("Shutdown: %v", err)
	}
	if got := files(t, filepath.Join(n.cfg.backups, "17")); len(got) != 0 {
		t.Errorf("files after the cut backup: %q", got)
	}
}

func TestFreeSpace(t *testing.T) {
	dir := t.TempDir()
	free, err := freeSpace(dir)
	if err != nil || free == 0 {
		t.Fatalf("freeSpace = %d, %v; want some", free, err)
	}
	if free, err := freeSpace(filepath.Join(dir, "missing")); free != 0 || err == nil {
		t.Errorf("freeSpace of a missing directory = %d, %v; want 0 and an error", free, err)
	}
	// df says the same, in bytes, give or take what others write meanwhile.
	out, err := exec.Command("df", "--output=avail", "-B1", dir).Output()
	if err != nil {
		t.Skipf("df: %v", err)
	}
	fields := strings.Fields(string(out))
	avail, err := strconv.ParseUint(fields[len(fields)-1], 10, 64)
	if err != nil {
		t.Fatalf("df's answer %q: %v", out, err)
	}
	if free < avail/2 || free > avail*2 {
		t.Errorf("freeSpace = %d bytes, df says %d", free, avail)
	}
}

func TestCapWriter(t *testing.T) {
	const floor = 1 << 30
	var looks int
	var out bytes.Buffer
	free := uint64(floor)
	c := &capWriter{w: &out, max: 2 * freeCheckEvery, minFree: floor, free: func() (uint64, error) {
		looks++
		return free, nil
	}}
	big := make([]byte, freeCheckEvery)
	steps := []struct {
		name      string
		write     int
		wantN     int
		wantErr   bool
		wantLooks int
	}{
		{name: "the first write looks, and the floor itself is enough", write: 1, wantN: 1, wantLooks: 1},
		{name: "no look until freeCheckEvery more bytes", write: freeCheckEvery - 1, wantN: freeCheckEvery - 1, wantLooks: 1},
		{name: "a look once they are written", write: 1, wantN: 1, wantLooks: 2},
		{name: "then none again for a while", write: 10, wantN: 10, wantLooks: 2},
		{name: "over the cap: nothing written", write: freeCheckEvery, wantErr: true, wantLooks: 2},
	}
	written := 0
	for _, s := range steps {
		n, err := c.Write(big[:s.write])
		written += n
		if n != s.wantN || (err != nil) != s.wantErr || looks != s.wantLooks || out.Len() != written {
			t.Fatalf("%s: Write = %d, %v after %d looks, %d bytes out; want %d, error %t, %d looks",
				s.name, n, err, looks, out.Len(), s.wantN, s.wantErr, s.wantLooks)
		}
	}

	free = floor - 1
	c = &capWriter{w: &out, max: freeCheckEvery, minFree: floor, free: func() (uint64, error) { return free, nil }}
	if n, err := c.Write([]byte("x")); n != 0 || err == nil {
		t.Errorf("Write under the floor = %d, %v; want 0 and an error", n, err)
	}
}

// vanishing is a directory entry whose file is gone by the time it is
// looked at.
type vanishing struct{ name string }

func (v vanishing) Name() string             { return v.name }
func (vanishing) IsDir() bool                { return false }
func (vanishing) Type() fs.FileMode          { return 0 }
func (vanishing) Info() (fs.FileInfo, error) { return nil, fs.ErrNotExist }

func TestABackupDeletedWhileListedIsLeftOut(t *testing.T) {
	name := nodeapi.NewBackupName(time.Now(), nodeapi.BackupManual).String() + backupSuffix
	if b, ok := asBackup(vanishing{name}); ok {
		t.Errorf("asBackup of a deleted backup = %+v, want it left out", b)
	}
}

func TestOpenNeedsItsDirectories(t *testing.T) {
	for missing, opts := range map[string]Options{
		"backups": {Servers: t.TempDir()},
		"servers": {Backups: t.TempDir()},
	} {
		if _, err := Open(t.Context(), &fakeRunner{}, opts); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("Open = %v, want an error naming the %s directory", err, missing)
		}
	}
}
