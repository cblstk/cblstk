package panel

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// fakeNode records what the panel asks of it. The test feeds state events
// through events, which Watch hands out as is.
type fakeNode struct {
	events chan nodeapi.StateEvent

	mu        sync.Mutex
	err       error // returned by every action when set
	started   []nodeapi.Server
	stopped   []int64
	commands  []string
	history   []byte
	unknown   bool // StreamConsole reports the server as unknown
	live      []nodeapi.Status
	listErr   error
	calls     []string // ListServers and Watch, in order
	stats     nodeapi.Stats
	statsErr  error
	backups   map[int64]nodeapi.Backups // what Backups returns, by server
	tasks     []string                  // the backup calls, as "backup 1 manual" or "delete 1 <name>"
	onDelete  func()                    // called by DeleteServer when set
	taskErr   error                     // returned by the calls in tasks when set
	sleeps    []nodeapi.Server          // what SleepServer was handed
	sleepErr  error                     // returned by SleepServer when set
	updateErr error                     // returned by UpdateServer when set
	updates   []nodeapi.Server          // what UpdateServer was handed
	files     map[string]string         // in files_test.go
	installs  []nodeapi.FileInstall     // what InstallFiles was handed
	removeErr error                     // returned by RemoveFile for a jar when set
	packs     []nodeapi.PackUpdate      // what UpdatePack was handed
	packErr   error                     // returned by UpdatePack when set
	holds     bool                      // an update of a modpack goes on until free is called
	held      int64                     // the server whose modpack is being updated
}

func (f *fakeNode) ListServers(context.Context) ([]nodeapi.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "ListServers")
	return f.live, f.listErr
}

func (f *fakeNode) StartServer(_ context.Context, s nodeapi.Server) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, s)
	return f.err
}

func (f *fakeNode) StopServer(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return f.err
}

func (f *fakeNode) UpdateServer(_ context.Context, s nodeapi.Server) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, s)
	return cmp.Or(f.updateErr, f.err)
}

func (f *fakeNode) SleepServer(_ context.Context, s nodeapi.Server) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sleeps = append(f.sleeps, s)
	return cmp.Or(f.sleepErr, f.err)
}

func (f *fakeNode) SendCommand(_ context.Context, _ int64, cmd string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, cmd)
	return f.err
}

func (f *fakeNode) StreamConsole(context.Context, int64) ([]byte, <-chan []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unknown {
		return nil, nil, nodeapi.ErrUnknownServer
	}
	live := make(chan []byte, 1)
	live <- []byte("live")
	return f.history, live, f.err
}

func (f *fakeNode) Stats(context.Context, int64) (nodeapi.Stats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats, f.statsErr
}

func (f *fakeNode) InstallServer(_ context.Context, s nodeapi.Server, d nodeapi.Download) error {
	return f.task("install %d %s", s.ID, d.File())
}

func (f *fakeNode) InstallPack(_ context.Context, s nodeapi.Server, d nodeapi.Download, p nodeapi.Modpack) error {
	return f.task("install %d %s and %d files of %s", s.ID, d.File(), len(p.Files()), p.URL())
}

func (f *fakeNode) UpdatePack(_ context.Context, s nodeapi.Server, d nodeapi.Download, u nodeapi.PackUpdate) error {
	if err := cmp.Or(f.task("update %d with %s to %s", s.ID, d.File(), u.Version), f.packErr); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.packs = append(f.packs, u)
	if f.holds {
		f.held = s.ID
	}
	return nil
}

func (f *fakeNode) DeleteServer(_ context.Context, s nodeapi.Server) error {
	if f.onDelete != nil {
		f.onDelete()
	}
	return f.task("delete server %d", s.ID)
}

func (f *fakeNode) Backup(_ context.Context, s nodeapi.Server, kind nodeapi.BackupKind) error {
	return f.task("backup %d %v", s.ID, kind)
}

func (f *fakeNode) RestoreBackup(_ context.Context, s nodeapi.Server, name nodeapi.BackupName) error {
	return f.task("restore %d %v", s.ID, name)
}

func (f *fakeNode) RestoreCopy(_ context.Context, s nodeapi.Server, content io.Reader) error {
	f.mu.Lock()
	refused := f.taskErr
	f.mu.Unlock()
	if refused != nil {
		return refused // without a look at content, as a node does
	}
	got, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	return f.task("restore %d from a copy: %s", s.ID, got)
}

func (f *fakeNode) Backups(_ context.Context, id int64) (nodeapi.Backups, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.backups[id]
	if f.held == id {
		b.Task = nodeapi.TaskPack
	}
	return b, f.err
}

func (f *fakeNode) OpenBackup(_ context.Context, id int64, name nodeapi.BackupName) (io.ReadCloser, error) {
	if err := f.task("open %d %v", id, name); err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader("backup " + name.String())), nil
}

func (f *fakeNode) DeleteBackup(_ context.Context, id int64, name nodeapi.BackupName) error {
	return f.task("delete %d %v", id, name)
}

// task records a call that starts a task or works on a backup and returns f.err.
func (f *fakeNode) task(format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, fmt.Sprintf(format, args...))
	return cmp.Or(f.taskErr, f.err)
}

func (f *fakeNode) Watch(context.Context) <-chan nodeapi.StateEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Watch")
	return f.events
}

// emit hands ev to the panel and returns once it is recorded: the consumer
// takes the next event only after finishing the last one.
func (f *fakeNode) emit(ev nodeapi.StateEvent) {
	f.events <- ev
	f.events <- nodeapi.StateEvent{ServerID: -1, To: nodeapi.StateRunning} // a no-op barrier
}

type fixture struct {
	db     *sql.DB
	node   *fakeNode
	source *fakeLoaders
	svc    *Service
	logs   *bytes.Buffer
}

// newFixture opens a fresh database, runs seed against it, then starts the
// service on a fake node.
func newFixture(t *testing.T, seed ...string) *fixture {
	t.Helper()
	return newFixtureOn(t, nil, seed...)
}

// newFixtureOn is newFixture on a node that already runs live.
func newFixtureOn(t *testing.T, live []nodeapi.Status, seed ...string) *fixture {
	t.Helper()
	return newFixtureNode(t, &fakeNode{events: make(chan nodeapi.StateEvent), live: live}, seed...)
}

// newFixtureNode is newFixture on node.
func newFixtureNode(t *testing.T, node *fakeNode, seed ...string) *fixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	for _, q := range seed {
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	f := &fixture{
		db: database, node: node, logs: &bytes.Buffer{},
		source: &fakeLoaders{games: []string{"26.4", "26.3", "26.2"}, build: "7"},
	}
	log := slog.New(slog.NewTextHandler(f.logs, nil))
	f.svc, err = New(ctx, database, f.node, Options{Servers: serversDir, Loaders: f.source, Log: log})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		<-f.svc.Done()
		_ = database.Close()
	})
	return f
}

const (
	seedDemo = `INSERT INTO servers (id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb)
		VALUES (1, 'demo', 1, '/srv/demo', 'server.jar', 'java', '["-XX:+UseG1GC","-Dname=a b"]', 25565, 2048)`
	seedOther = `INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb)
		VALUES (2, 'another', 1, '/srv/another', 'paper.jar', '/usr/bin/java', 25566, 1024)`
)

func (f *fixture) query(t *testing.T, q string) string {
	t.Helper()
	var s sql.NullString
	if err := f.db.QueryRowContext(context.Background(), q).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s.String
}

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func event(id int64, from, to nodeapi.State, minute int) nodeapi.StateEvent {
	return nodeapi.StateEvent{ServerID: id, From: from, To: to, At: t0.Add(time.Duration(minute) * time.Minute)}
}

func TestRecordStateAndUsage(t *testing.T) {
	f := newFixture(t, seedDemo)
	steps := []struct {
		ev        nodeapi.StateEvent
		wantState string
		wantUsage string // every usage row as started|stopped|mem, by start
	}{
		{
			ev:        event(1, nodeapi.StateStopped, nodeapi.StateStarting, 0),
			wantState: "starting",
			wantUsage: "2026-12-09T10:00:00.000Z||2048",
		},
		{
			ev:        event(1, nodeapi.StateStarting, nodeapi.StateRunning, 1),
			wantState: "running",
			wantUsage: "2026-12-09T10:00:00.000Z||2048",
		},
		{
			ev:        event(1, nodeapi.StateRunning, nodeapi.StateStopping, 5),
			wantState: "stopping",
			wantUsage: "2026-12-09T10:00:00.000Z||2048",
		},
		{
			ev:        event(1, nodeapi.StateStopping, nodeapi.StateStopped, 6),
			wantState: "stopped",
			wantUsage: "2026-12-09T10:00:00.000Z|2026-12-09T10:06:00.000Z|2048",
		},
		{
			ev:        event(1, nodeapi.StateStopped, nodeapi.StateSleeping, 7),
			wantState: "sleeping",
			wantUsage: "2026-12-09T10:00:00.000Z|2026-12-09T10:06:00.000Z|2048",
		},
		{
			ev:        event(1, nodeapi.StateSleeping, nodeapi.StateStarting, 10),
			wantState: "starting",
			wantUsage: "2026-12-09T10:00:00.000Z|2026-12-09T10:06:00.000Z|2048,2026-12-09T10:10:00.000Z||2048",
		},
		{
			ev:        event(1, nodeapi.StateStarting, nodeapi.StateCrashed, 11),
			wantState: "crashed",
			wantUsage: "2026-12-09T10:00:00.000Z|2026-12-09T10:06:00.000Z|2048,2026-12-09T10:10:00.000Z|2026-12-09T10:11:00.000Z|2048",
		},
	}
	for _, st := range steps {
		f.node.emit(st.ev)
		if got := f.query(t, "SELECT state FROM servers WHERE id = 1"); got != st.wantState {
			t.Errorf("after %s -> %s: state = %q, want %q", st.ev.From, st.ev.To, got, st.wantState)
		}
		got := f.query(t, `SELECT group_concat(started_at || '|' || coalesce(stopped_at, '') || '|' || mem_limit_mb, ',')
			FROM (SELECT * FROM usage WHERE server_id = 1 ORDER BY started_at)`)
		if got != st.wantUsage {
			t.Errorf("after %s -> %s: usage = %q, want %q", st.ev.From, st.ev.To, got, st.wantUsage)
		}
	}
	if f.logs.Len() != 0 {
		t.Errorf("unexpected log output: %s", f.logs)
	}
}

func TestRecordUnknownServerIsLogged(t *testing.T) {
	f := newFixture(t, seedDemo)
	f.node.emit(event(99, nodeapi.StateStopped, nodeapi.StateStarting, 0))
	if got := f.query(t, "SELECT count(*) FROM usage"); got != "0" {
		t.Errorf("usage rows = %s, want 0", got)
	}
	if !strings.Contains(f.logs.String(), "server_id=99") {
		t.Errorf("logs = %q, want a failure for server 99", f.logs)
	}
	// The consumer keeps going after a failure.
	f.node.emit(event(1, nodeapi.StateStopped, nodeapi.StateStarting, 1))
	if got := f.query(t, "SELECT state FROM servers WHERE id = 1"); got != "starting" {
		t.Errorf("state after a failed event = %q, want starting", got)
	}
}

func TestReconcileAtStart(t *testing.T) {
	f := newFixture(t,
		seedDemo, seedOther,
		`INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb, state)
			VALUES (3, 'c', 1, '/srv/c', 's.jar', 'java', 1, 512, 'crashed'),
			       (4, 'd', 1, '/srv/d', 's.jar', 'java', 1, 512, 'starting'),
			       (5, 'e', 1, '/srv/e', 's.jar', 'java', 1, 512, 'stopping')`,
		`UPDATE servers SET state = 'running' WHERE id = 1`,
		`INSERT INTO usage (server_id, started_at, stopped_at, mem_limit_mb) VALUES
			(1, '2026-01-01T00:00:00.000Z', NULL, 2048),
			(2, '2026-01-01T00:00:00.000Z', '2026-01-01T01:00:00.000Z', 1024)`,
	)
	if got := f.query(t, "SELECT group_concat(id || '=' || state, ',') FROM (SELECT * FROM servers ORDER BY id)"); got != "1=stopped,2=stopped,3=crashed,4=stopped,5=stopped" {
		t.Errorf("states after reconcile = %s", got)
	}
	if got := f.query(t, "SELECT count(*) FROM usage WHERE stopped_at IS NULL"); got != "0" {
		t.Errorf("open usage rows after reconcile = %s, want 0", got)
	}
	if got := f.query(t, "SELECT stopped_at FROM usage WHERE server_id = 2"); got != "2026-01-01T01:00:00.000Z" {
		t.Errorf("a closed usage row changed: stopped_at = %s", got)
	}
	closed, err := time.Parse(timeFormat, f.query(t, "SELECT stopped_at FROM usage WHERE server_id = 1"))
	if err != nil || time.Since(closed) > time.Minute || time.Since(closed) < 0 {
		t.Errorf("open usage row closed at %v (%v), want now", closed, err)
	}
}

func TestReconcileKeepsWhatTheNodeRuns(t *testing.T) {
	// The node took back servers 1 and 5, which outlived cblstk; it also
	// knows 6, stopped, and 99, which the panel does not.
	live := []nodeapi.Status{
		{ServerID: 1, State: nodeapi.StateRunning},
		{ServerID: 5, State: nodeapi.StateStarting},
		{ServerID: 6, State: nodeapi.StateStopped},
		{ServerID: 99, State: nodeapi.StateRunning},
	}
	f := newFixtureOn(t, live,
		seedDemo, seedOther,
		`INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb, state)
			VALUES (4, 'd', 1, '/srv/d', 's.jar', 'java', 1, 512, 'starting'),
			       (5, 'e', 1, '/srv/e', 's.jar', 'java', 1, 768, 'stopping'),
			       (6, 'f', 1, '/srv/f', 's.jar', 'java', 1, 512, 'running')`,
		`UPDATE servers SET state = 'running' WHERE id = 1`,
		`INSERT INTO usage (server_id, started_at, stopped_at, mem_limit_mb) VALUES
			(1, '2026-01-01T00:00:00.000Z', NULL, 2048),
			(4, '2026-01-01T00:00:00.000Z', NULL, 512),
			(6, '2026-01-01T00:00:00.000Z', NULL, 512)`,
	)
	if got := f.query(t, "SELECT group_concat(id || '=' || state, ',') FROM (SELECT * FROM servers ORDER BY id)"); got != "1=running,2=stopped,4=stopped,5=starting,6=stopped" {
		t.Errorf("states after reconcile = %s", got)
	}
	// Server 1 keeps its usage row; 5 had none and gets one from now, at its
	// memory limit; the rows of 4 and 6, which no longer run, are closed.
	if got := f.query(t, "SELECT group_concat(server_id || ':' || mem_limit_mb, ',') FROM (SELECT * FROM usage WHERE stopped_at IS NULL ORDER BY server_id)"); got != "1:2048,5:768" {
		t.Errorf("open usage rows = %s, want servers 1 and 5", got)
	}
	if got := f.query(t, "SELECT started_at FROM usage WHERE server_id = 1"); got != "2026-01-01T00:00:00.000Z" {
		t.Errorf("server 1's usage row started_at = %s, want it untouched", got)
	}
	opened, err := time.Parse(timeFormat, f.query(t, "SELECT started_at FROM usage WHERE server_id = 5"))
	if err != nil || time.Since(opened) > time.Minute || time.Since(opened) < 0 {
		t.Errorf("server 5's usage row started at %v (%v), want now", opened, err)
	}
	if got := f.query(t, "SELECT count(*) FROM usage WHERE server_id IN (4, 6) AND stopped_at IS NULL"); got != "0" {
		t.Errorf("open usage rows of servers no longer running = %s, want 0", got)
	}
	// The node gets the spec of every server it knows that the panel has.
	var updated []int64
	for _, s := range f.node.updates {
		updated = append(updated, s.ID)
	}
	if !slices.Equal(updated, []int64{1, 5, 6}) {
		t.Errorf("UpdateServer of %v, want servers 1, 5 and 6", updated)
	}
	if len(f.node.updates) > 0 && f.node.updates[0].Port != 25565 {
		t.Errorf("UpdateServer handed %+v, want server 1's spec", f.node.updates[0])
	}
	// The panel watches before it asks, so no change between the two is lost.
	if got := f.node.calls; len(got) < 2 || got[0] != "Watch" || got[1] != "ListServers" {
		t.Errorf("node calls = %q, want Watch, then ListServers", got)
	}
}

const seedSleepers = `INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb, state, sleep_after_min)
	VALUES (3, 'c', 1, '/srv/c', 's.jar', 'java', 25567, 512, 'sleeping', 10),
	       (4, 'd', 1, '/srv/d', 's.jar', 'java', 25568, 512, 'sleeping', 0)`

func TestReconcileKeepsSleepersAsleep(t *testing.T) {
	f := newFixture(t, seedDemo, seedSleepers)
	if got := f.query(t, "SELECT group_concat(id || '=' || state, ',') FROM (SELECT * FROM servers ORDER BY id)"); got != "1=stopped,3=sleeping,4=sleeping" {
		t.Errorf("states after reconcile = %s, want the sleepers sleeping", got)
	}
	type sleep struct {
		id, port int
		after    time.Duration
	}
	var slept []sleep
	for _, s := range f.node.sleeps {
		slept = append(slept, sleep{int(s.ID), s.Port, s.SleepAfter})
	}
	want := []sleep{{3, 25567, 10 * time.Minute}, {4, 25568, 0}}
	if !slices.Equal(slept, want) {
		t.Errorf("SleepServer of %+v, want %+v", slept, want)
	}
}

func TestReconcileStopsASleeperThatCannotSleep(t *testing.T) {
	node := &fakeNode{events: make(chan nodeapi.StateEvent), sleepErr: errors.New("address already in use")}
	f := newFixtureNode(t, node, seedDemo, seedSleepers)
	if got := f.query(t, "SELECT group_concat(id || '=' || state, ',') FROM (SELECT * FROM servers ORDER BY id)"); got != "1=stopped,3=stopped,4=stopped" {
		t.Errorf("states after reconcile = %s, want the sleepers stopped", got)
	}
	if !strings.Contains(f.logs.String(), "address already in use") {
		t.Errorf("log = %q, want why the server could not sleep", f.logs.String())
	}
}

func TestReconcileLogsWhatItCouldNotRecord(t *testing.T) {
	node := &fakeNode{events: make(chan nodeapi.StateEvent), sleepErr: errors.New("address already in use")}
	refuse := `CREATE TRIGGER refuse BEFORE UPDATE OF state ON servers
		WHEN NEW.id = 4 AND NEW.state = 'stopped' BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`
	f := newFixtureNode(t, node, seedDemo, seedSleepers, refuse)
	if got := f.query(t, "SELECT group_concat(id || '=' || state, ',') FROM (SELECT * FROM servers ORDER BY id)"); got != "1=stopped,3=stopped,4=sleeping" {
		t.Errorf("states after reconcile = %s, want server 4 as it was", got)
	}
	if !strings.Contains(f.logs.String(), "record a server stopped") || !strings.Contains(f.logs.String(), "disk I/O error") {
		t.Errorf("log = %q, want the failure to record server 4 stopped", f.logs.String())
	}
}

func TestReconcileLogsASpecTheNodeRefused(t *testing.T) {
	live := []nodeapi.Status{{ServerID: 1, State: nodeapi.StateRunning}}
	node := &fakeNode{events: make(chan nodeapi.StateEvent), live: live, updateErr: errors.New("node busy")}
	f := newFixtureNode(t, node, seedDemo)
	if !strings.Contains(f.logs.String(), "hand the node a server's spec") || !strings.Contains(f.logs.String(), "node busy") {
		t.Errorf("log = %q, want the refused spec and why", f.logs.String())
	}
}

func TestReconcileLeavesASleeperTheNodeKeeps(t *testing.T) {
	live := []nodeapi.Status{{ServerID: 3, State: nodeapi.StateSleeping}}
	f := newFixtureOn(t, live, seedDemo, seedSleepers)
	if len(f.node.sleeps) != 1 || f.node.sleeps[0].ID != 4 {
		t.Errorf("SleepServer of %+v, want only server 4: the node keeps 3 asleep", f.node.sleeps)
	}
	if len(f.node.updates) != 1 || f.node.updates[0].SleepAfter != 10*time.Minute {
		t.Errorf("UpdateServer of %+v, want server 3's spec", f.node.updates)
	}
}

func TestNewFailsWhenTheNodeCannotList(t *testing.T) {
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	node := &fakeNode{events: make(chan nodeapi.StateEvent), listErr: errors.New("node unreachable")}
	if _, err := New(context.Background(), database, node, Options{Log: slog.New(slog.DiscardHandler)}); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Errorf("New = %v, want the node's error", err)
	}
}

func TestServers(t *testing.T) {
	f := newFixture(t, seedDemo, seedOther, `UPDATE servers SET sleep_after_min = 5, backup_every_h = 6, backup_keep = 3 WHERE id = 2`)
	ctx := context.Background()
	list, err := f.svc.Servers(ctx, CLI)
	if err != nil {
		t.Fatalf("Servers: %v", err)
	}
	demo := Server{
		ID: 1, Name: "demo", Dir: "/srv/demo", Jar: "server.jar", JavaPath: "java",
		JavaArgs: []string{"-XX:+UseG1GC", "-Dname=a b"}, Port: 25565, MemLimitMB: 2048, State: nodeapi.StateStopped,
		Settings: ServerSettings{BackupKeep: 7}, Offsite: true,
	}
	another := Server{
		ID: 2, Name: "another", Dir: "/srv/another", Jar: "paper.jar", JavaPath: "/usr/bin/java",
		Port: 25566, MemLimitMB: 1024, State: nodeapi.StateStopped,
		Settings: ServerSettings{SleepAfterMin: 5, BackupEveryH: 6, BackupKeep: 3}, Offsite: true,
	}
	if !reflect.DeepEqual(list, []Server{another, demo}) {
		t.Errorf("Servers = %+v, want another then demo", list)
	}
	got, err := f.svc.Server(ctx, CLI, 1)
	if err != nil || !reflect.DeepEqual(got, demo) {
		t.Errorf("Server(1) = %+v, %v; want %+v", got, err, demo)
	}
	if _, err := f.svc.Server(ctx, CLI, 42); !errors.Is(err, ErrNotFound) {
		t.Errorf("Server(42): %v, want ErrNotFound", err)
	}
}

func TestServerBadJavaArgs(t *testing.T) {
	f := newFixture(t, seedDemo, `UPDATE servers SET java_args = 'not json' WHERE id = 1`)
	if _, err := f.svc.Server(context.Background(), CLI, 1); err == nil {
		t.Error("Server with unreadable java_args succeeded")
	}
	if _, err := f.svc.Servers(context.Background(), CLI); err == nil {
		t.Error("Servers with unreadable java_args succeeded")
	}
}

func TestActions(t *testing.T) {
	f := newFixture(t, seedDemo)
	ctx := context.Background()

	if err := f.svc.Start(ctx, CLI, 1); err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := nodeapi.Server{
		ID: 1, Dir: "/srv/demo", Jar: "server.jar", JavaPath: "java",
		JavaArgs: []string{"-XX:+UseG1GC", "-Dname=a b"}, MemLimitMB: 2048, Port: 25565,
	}
	if !reflect.DeepEqual(f.node.started, []nodeapi.Server{want}) {
		t.Errorf("node started %+v, want %+v", f.node.started, want)
	}
	if err := f.svc.Stop(ctx, CLI, 1); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := f.svc.SendCommand(ctx, CLI, 1, "say hi"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	if !reflect.DeepEqual(f.node.stopped, []int64{1}) || !reflect.DeepEqual(f.node.commands, []string{"say hi"}) {
		t.Errorf("node stopped %v and got commands %q", f.node.stopped, f.node.commands)
	}

	errNode := errors.New("node says no")
	f.node.err = errNode
	for name, call := range map[string]func() error{
		"Start":       func() error { return f.svc.Start(ctx, CLI, 1) },
		"Stop":        func() error { return f.svc.Stop(ctx, CLI, 1) },
		"SendCommand": func() error { return f.svc.SendCommand(ctx, CLI, 1, "list") },
	} {
		if err := call(); !errors.Is(err, errNode) {
			t.Errorf("%s: %v, want the node's error", name, err)
		}
	}
}

func TestActionsOnUnknownServer(t *testing.T) {
	f := newFixture(t, seedDemo)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"Start":       func() error { return f.svc.Start(ctx, CLI, 42) },
		"Stop":        func() error { return f.svc.Stop(ctx, CLI, 42) },
		"SendCommand": func() error { return f.svc.SendCommand(ctx, CLI, 42, "list") },
		"Console":     func() error { _, _, err := f.svc.Console(ctx, CLI, 42); return err },
	} {
		if err := call(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
	if len(f.node.started)+len(f.node.stopped)+len(f.node.commands) != 0 {
		t.Error("the node was asked about a server the panel does not have")
	}
}

func TestConsole(t *testing.T) {
	f := newFixture(t, seedDemo)
	ctx := context.Background()

	f.node.history = []byte("hello\n")
	history, live, err := f.svc.Console(ctx, CLI, 1)
	if err != nil || string(history) != "hello\n" || string(<-live) != "live" {
		t.Errorf("Console = %q, live, %v; want the node's history and live output", history, err)
	}

	// A server the node has never run has an empty console that is closed.
	f.node.unknown = true
	history, live, err = f.svc.Console(ctx, CLI, 1)
	if err != nil || len(history) != 0 {
		t.Fatalf("Console of a never-started server = %q, %v; want empty and no error", history, err)
	}
	if _, open := <-live; open {
		t.Error("live channel of a never-started server is open")
	}

	f.node.unknown = false
	errNode := errors.New("node says no")
	f.node.err = errNode
	if _, _, err := f.svc.Console(ctx, CLI, 1); !errors.Is(err, errNode) {
		t.Errorf("Console: %v, want the node's error", err)
	}
}

func TestDoneAfterCancel(t *testing.T) {
	f := newFixture(t)
	select {
	case <-f.svc.Done():
		t.Fatal("Done closed while the context is live")
	default:
	}
	// Cleanup cancels the context and waits on Done; reaching the end of
	// the test with cleanup passing proves it closes.
}

func TestNewFailsWithoutDatabase(t *testing.T) {
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatal(err)
	}
	database.Close()
	node := &fakeNode{events: make(chan nodeapi.StateEvent)}
	if _, err := New(context.Background(), database, node, Options{Log: slog.New(slog.DiscardHandler)}); err == nil {
		t.Error("New on a closed database succeeded")
	}
}

func TestDoneWhenTheNodeClosesWatch(t *testing.T) {
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "cblstk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	node := &fakeNode{events: make(chan nodeapi.StateEvent)}
	svc, err := New(context.Background(), database, node, Options{Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	close(node.events)
	select {
	case <-svc.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done did not close after the node closed its watch")
	}
}

// The node knows a server's new state as soon as an action returns; the
// database catches up when the panel records the event. Pages must show
// the node's state, or a fresh Start would still read "stopped".
func TestStateComesFromTheNode(t *testing.T) {
	tests := []struct {
		name     string
		live     []nodeapi.Status
		listErr  error
		want     map[int64]nodeapi.State
		wantLogs string
	}{
		{
			name: "node runs one of them",
			live: []nodeapi.Status{{ServerID: 1, State: nodeapi.StateStarting}},
			want: map[int64]nodeapi.State{1: nodeapi.StateStarting, 2: nodeapi.StateStopped},
		},
		{
			name: "node knows a server the panel does not",
			live: []nodeapi.Status{{ServerID: 9, State: nodeapi.StateRunning}, {ServerID: 2, State: nodeapi.StateCrashed}},
			want: map[int64]nodeapi.State{1: nodeapi.StateStopped, 2: nodeapi.StateCrashed},
		},
		{
			name:     "node unreachable: the recorded state, logged",
			live:     []nodeapi.Status{{ServerID: 1, State: nodeapi.StateRunning}},
			listErr:  errors.New("node gone"),
			want:     map[int64]nodeapi.State{1: nodeapi.StateStopped, 2: nodeapi.StateStopped},
			wantLogs: "node gone",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, seedDemo, seedOther)
			f.node.live, f.node.listErr = tt.live, tt.listErr
			ctx := context.Background()
			list, err := f.svc.Servers(ctx, CLI)
			if err != nil {
				t.Fatalf("Servers: %v", err)
			}
			if len(list) != 2 {
				t.Fatalf("Servers = %+v, want 2", list)
			}
			for _, srv := range list {
				if srv.State != tt.want[srv.ID] {
					t.Errorf("Servers: server %d is %s, want %s", srv.ID, srv.State, tt.want[srv.ID])
				}
				one, err := f.svc.Server(ctx, CLI, srv.ID)
				if err != nil || one.State != tt.want[srv.ID] {
					t.Errorf("Server(%d) = %s, %v; want %s", srv.ID, one.State, err, tt.want[srv.ID])
				}
			}
			if !strings.Contains(f.logs.String(), tt.wantLogs) {
				t.Errorf("logs %q, want %q", f.logs, tt.wantLogs)
			}
			if got := f.query(t, "SELECT state FROM servers WHERE id = 1"); got != "stopped" {
				t.Errorf("recorded state = %s; reading must not write", got)
			}
		})
	}
}
