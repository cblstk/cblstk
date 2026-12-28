package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db/migrations"
)

func openTemp(t *testing.T, name string) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}

func queryString(t *testing.T, db *sql.DB, query string) string {
	t.Helper()
	var s string
	if err := db.QueryRowContext(context.Background(), query).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

func TestOpenSettings(t *testing.T) {
	db, path := openTemp(t, "cblstk.db")
	tests := []struct {
		query string
		want  string
	}{
		{query: "PRAGMA foreign_keys", want: "1"},
		{query: "PRAGMA journal_mode", want: "wal"},
		{query: "PRAGMA busy_timeout", want: "5000"},
		{query: "PRAGMA user_version", want: "12"},
		{query: "SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name)", want: "alert_targets,audit_log,deleted_usage,nodes,offsite_copies,offsite_target,oidc_links,oidc_providers,passkeys,push_browsers,recovery_codes,server_roles,servers,sessions,settings,sqlite_sequence,usage,users"},
		{query: "SELECT group_concat(name, ',') FROM nodes", want: "local"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			if got := queryString(t, db, tt.query); got != tt.want {
				t.Errorf("%s = %q, want %q", tt.query, got, tt.want)
			}
		})
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("database file mode = %o, want 600", mode)
	}
}

func TestOpenAgainKeepsData(t *testing.T) {
	db, path := openTemp(t, "cblstk.db")
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO servers (name, node_id, dir, jar, java_path, port, mem_limit_mb)
		VALUES ('demo', 1, '/srv/demo', 'server.jar', 'java', 25565, 2048)`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer again.Close()
	if got := queryString(t, again, "SELECT count(*) || ' ' || (SELECT count(*) FROM nodes) FROM servers"); got != "1 1" {
		t.Errorf("servers and nodes after reopening = %q, want %q", got, "1 1")
	}
}

func TestOpenOddPaths(t *testing.T) {
	for _, name := range []string{"with space.db", "hash#and?query.db", "percent%20.db"} {
		t.Run(name, func(t *testing.T) {
			db, path := openTemp(t, name)
			// Open creates the file itself, so ask SQLite which file it opened.
			if got := queryString(t, db, "SELECT file FROM pragma_database_list WHERE name = 'main'"); got != path {
				t.Errorf("SQLite opened %q, want %q", got, path)
			}
		})
	}
}

func TestOpenNewerSchema(t *testing.T) {
	db, path := openTemp(t, "cblstk.db")
	if _, err := db.ExecContext(context.Background(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	if again, err := Open(context.Background(), path); !errors.Is(err, ErrSchemaTooNew) {
		if again != nil {
			again.Close()
		}
		t.Errorf("Open of a newer database: %v, want ErrSchemaTooNew", err)
	}
}

func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name string
		path string
	}{
		{name: "missing directory", path: filepath.Join(dir, "missing", "cblstk.db")},
		{name: "path is a directory", path: dir},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if db, err := Open(context.Background(), tt.path); err == nil {
				db.Close()
				t.Errorf("Open(%q) succeeded, want an error", tt.path)
			}
		})
	}
}

func TestSchemaConstraints(t *testing.T) {
	db, _ := openTemp(t, "cblstk.db")
	ctx := context.Background()
	insert := func(name, state string, nodeID int) error {
		_, err := db.ExecContext(ctx, `INSERT INTO servers (name, node_id, dir, jar, java_path, port, mem_limit_mb, state)
			VALUES (?, ?, '/srv/x', 'server.jar', 'java', 25565, 1024, ?)`, name, nodeID, state)
		return err
	}
	tests := []struct {
		name     string
		giveName string
		state    string
		nodeID   int
		wantErr  bool
	}{
		{name: "valid", giveName: "a", state: "stopped", nodeID: 1},
		{name: "every state is allowed", giveName: "b", state: "crashed", nodeID: 1},
		{name: "sleeping", giveName: "e", state: "sleeping", nodeID: 1},
		{name: "unknown state", giveName: "c", state: "waking", nodeID: 1, wantErr: true},
		{name: "unknown node", giveName: "d", state: "stopped", nodeID: 99, wantErr: true},
		{name: "duplicate name", giveName: "a", state: "stopped", nodeID: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := insert(tt.giveName, tt.state, tt.nodeID); (err != nil) != tt.wantErr {
				t.Errorf("insert: %v, want error %t", err, tt.wantErr)
			}
		})
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO usage (server_id, started_at, mem_limit_mb) VALUES (99, '2026-01-01T00:00:00Z', 1024)`); err == nil {
		t.Error("usage row for an unknown server was accepted")
	}
	if got := queryString(t, db, "SELECT created_at FROM servers WHERE name = 'a'"); !strings.HasSuffix(got, "Z") || len(got) != len("2026-01-01T00:00:00.000Z") {
		t.Errorf("created_at = %q, want a UTC timestamp with milliseconds", got)
	}
}

func memDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMigrate(t *testing.T) {
	ctx := context.Background()
	v1 := fstest.MapFS{"0001_a.sql": {Data: []byte("CREATE TABLE a (x INTEGER);")}}
	v2 := fstest.MapFS{
		"0001_a.sql": v1["0001_a.sql"],
		"0002_b.sql": {Data: []byte("CREATE TABLE b (x INTEGER); INSERT INTO b VALUES (1);")},
	}

	db := memDB(t)
	if err := migrate(ctx, db, v1); err != nil {
		t.Fatalf("migrate v1: %v", err)
	}
	if err := migrate(ctx, db, v1); err != nil {
		t.Fatalf("migrate v1 again: %v", err)
	}
	if err := migrate(ctx, db, v2); err != nil {
		t.Fatalf("migrate v1 -> v2: %v", err)
	}
	if got := queryString(t, db, "PRAGMA user_version"); got != "2" {
		t.Errorf("user_version = %s, want 2", got)
	}
	if got := queryString(t, db, "SELECT count(*) FROM b"); got != "1" {
		t.Errorf("rows in b = %s, want 1 (migration 2 ran once)", got)
	}
	if err := migrate(ctx, db, v1); !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("migrate a v2 database with v1: %v, want ErrSchemaTooNew", err)
	}
}

func TestApplySkipsWhatAnotherProcessApplied(t *testing.T) {
	ctx := context.Background()
	db := memDB(t)
	m := migration{version: 1, name: "0001_a.sql", sql: "CREATE TABLE a (x INTEGER);"}
	if err := apply(ctx, db, m); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	// A second process that read version 0 before the first one committed.
	if err := apply(ctx, db, m); err != nil {
		t.Errorf("apply of a migration already at the database's version: %v, want it skipped", err)
	}
}

func TestMigrateFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	db := memDB(t)
	bad := fstest.MapFS{
		"0001_a.sql": {Data: []byte("CREATE TABLE a (x INTEGER);")},
		"0002_b.sql": {Data: []byte("CREATE TABLE b (x INTEGER); THIS IS NOT SQL;")},
	}
	err := migrate(ctx, db, bad)
	if err == nil || !strings.Contains(err.Error(), "0002_b.sql") {
		t.Fatalf("migrate with a broken migration: %v, want an error naming 0002_b.sql", err)
	}
	if got := queryString(t, db, "PRAGMA user_version"); got != "1" {
		t.Errorf("user_version = %s, want 1 (the broken migration rolled back)", got)
	}
	if got := queryString(t, db, "SELECT count(*) FROM sqlite_schema WHERE name = 'b'"); got != "0" {
		t.Error("table b exists: the broken migration was not rolled back")
	}
}

func TestLoadMigrationsRejects(t *testing.T) {
	sql := &fstest.MapFile{Data: []byte("SELECT 1;")}
	tests := []struct {
		name    string
		fsys    fstest.MapFS
		wantErr string
	}{
		{name: "gap", fsys: fstest.MapFS{"0001_a.sql": sql, "0003_c.sql": sql}, wantErr: `"0003_c.sql": want version 2`},
		{name: "duplicate version", fsys: fstest.MapFS{"0001_a.sql": sql, "0001_b.sql": sql}, wantErr: `"0001_b.sql": want version 2`},
		{name: "not starting at 1", fsys: fstest.MapFS{"0002_b.sql": sql}, wantErr: `"0002_b.sql": want version 1`},
		{name: "bad name", fsys: fstest.MapFS{"0001-a.sql": sql}, wantErr: "NNNN_name.sql"},
		{name: "not sql", fsys: fstest.MapFS{"0001_a.txt": sql}, wantErr: "NNNN_name.sql"},
		{name: "upper case", fsys: fstest.MapFS{"0001_A.sql": sql}, wantErr: "NNNN_name.sql"},
		{name: "a directory", fsys: fstest.MapFS{"0001_a.sql/x": sql}, wantErr: `"0001_a.sql"`},
	}
	if _, err := loadMigrations(os.DirFS(filepath.Join(t.TempDir(), "missing"))); err == nil {
		t.Error("loadMigrations of a missing directory succeeded")
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if ms, err := loadMigrations(tt.fsys); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("loadMigrations = %d migrations, %v; want an error containing %s", len(ms), err, tt.wantErr)
			}
		})
	}
}

func TestEmbeddedMigrationsLoad(t *testing.T) {
	ms, err := loadMigrations(migrations.FS)
	if err != nil {
		t.Fatalf("embedded migrations: %v", err)
	}
	if len(ms) == 0 || ms[0].name != "0001_init.sql" {
		t.Errorf("first embedded migration = %v, want 0001_init.sql", ms)
	}
}

// TestOpenTightensLooseFiles checks that a database left readable by
// others, by hand or by a restored backup, is made owner-only again before
// it is used, with the -wal and -shm files of a run still holding them: they
// hold password hashes and TOTP secrets too.
func TestOpenTightensLooseFiles(t *testing.T) {
	first, path := openTemp(t, "cblstk.db")
	if _, err := first.ExecContext(t.Context(), `INSERT INTO users (username, password_hash) VALUES ('alice', 'x')`); err != nil {
		t.Fatal(err)
	}
	files := []string{path, path + "-wal", path + "-shm"}
	for _, p := range files {
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	second, err := Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	for _, p := range files {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s mode = %o, want 600", filepath.Base(p), mode)
		}
	}
}

// keysDB opens a database the way Open does, foreign keys on, on one
// connection, so a test sees the connection a migration used.
func keysDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "k.db")))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMigrateRebuildsWithForeignKeysOff(t *testing.T) {
	const schema = `CREATE TABLE p (id INTEGER PRIMARY KEY);
		CREATE TABLE c (p_id INTEGER NOT NULL REFERENCES p (id) ON DELETE CASCADE);
		INSERT INTO p VALUES (1), (2); INSERT INTO c VALUES (1), (2);`
	const rebuild = `CREATE TABLE p_new (id INTEGER PRIMARY KEY AUTOINCREMENT);
		INSERT INTO p_new SELECT id FROM p;
		DROP TABLE p;
		ALTER TABLE p_new RENAME TO p;`
	tests := []struct {
		name      string
		second    string
		wantErr   string
		wantChild string // rows in c afterwards
		wantVer   string
	}{
		{name: "the header keeps the children", second: "-- cblstk: foreign keys off\n" + rebuild, wantChild: "2", wantVer: "2"},
		{name: "without it the drop cascades", second: rebuild, wantChild: "0", wantVer: "2"},
		{
			name:    "a dangling key fails the check",
			second:  "-- cblstk: foreign keys off\n" + rebuild + "\nDELETE FROM p WHERE id = 2;",
			wantErr: "foreign key check: a row of c refers to a missing p", wantChild: "2", wantVer: "1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			db := keysDB(t)
			fsys := fstest.MapFS{
				"0001_a.sql": {Data: []byte(schema)},
				"0002_b.sql": {Data: []byte(tt.second)},
			}
			err := migrate(ctx, db, fsys)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("migrate = %v, want error %q", err, tt.wantErr)
			}
			if got := queryString(t, db, "SELECT count(*) FROM c"); got != tt.wantChild {
				t.Errorf("rows in c = %s, want %s", got, tt.wantChild)
			}
			if got := queryString(t, db, "PRAGMA user_version"); got != tt.wantVer {
				t.Errorf("user_version = %s, want %s", got, tt.wantVer)
			}
			if got := queryString(t, db, "PRAGMA foreign_keys"); got != "1" {
				t.Errorf("foreign_keys = %s afterwards, want 1", got)
			}
		})
	}
}

// mustExecAll runs each statement, failing the test on the first error.
func mustExecAll(t *testing.T, db *sql.DB, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		mustExec(t, db, q)
	}
}

// dump returns every row of the tables that refer to servers, and the
// servers' own columns from before 0003, as one string.
func dump(t *testing.T, db *sql.DB) string {
	t.Helper()
	return queryString(t, db, `SELECT
		(SELECT group_concat(id || name || node_id || dir || jar || java_path || java_args || port || mem_limit_mb || state || created_at, ';') FROM servers) || '|' ||
		(SELECT group_concat(user_id || server_id || role, ';') FROM server_roles) || '|' ||
		(SELECT group_concat(server_id || started_at || coalesce(stopped_at, '-') || mem_limit_mb, ';') FROM usage) || '|' ||
		(SELECT group_concat(id || coalesce(user_id, '-') || coalesce(server_id, '-') || action || detail || at, ';') FROM audit_log)`)
}

// migrateWith brings db to the last of the named embedded migrations.
func migrateWith(t *testing.T, db *sql.DB, names ...string) {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, name := range names {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: data}
	}
	if err := migrate(context.Background(), db, fsys); err != nil {
		t.Fatalf("migrate to %s: %v", names[len(names)-1], err)
	}
}

func TestMigration0003(t *testing.T) {
	ctx := context.Background()
	db := keysDB(t)
	migrateWith(t, db, "0001_init.sql", "0002_auth.sql")
	mustExecAll(t, db,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'ana', 'x'), (2, 'bo', 'y')`,
		`INSERT INTO servers (id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb, state)
			VALUES (1, 'a', 1, '/srv/a', 'a.jar', 'java', '-Xss1M', 25565, 1024, 'running'),
			       (2, 'b', 1, '/srv/b', 'b.jar', 'java', '', 25566, 2048, 'crashed'),
			       (3, 'c', 1, '/srv/c', 'c.jar', 'java', '', 25567, 512, 'stopped')`,
		`INSERT INTO server_roles VALUES (1, 1, 'owner'), (2, 1, 'viewer'), (2, 2, 'operator')`,
		`INSERT INTO usage VALUES (1, '2026-01-01T00:00:00Z', '2026-01-01T01:00:00Z', 1024), (1, '2026-01-02T00:00:00Z', NULL, 1024)`,
		`INSERT INTO audit_log (user_id, server_id, action) VALUES (1, 1, 'start'), (NULL, NULL, 'login_failed'), (2, 2, 'stop')`,
	)
	want := dump(t, db)

	migrateWith(t, db, "0001_init.sql", "0002_auth.sql", "0003_m4.sql")
	if got := dump(t, db); got != want {
		t.Errorf("rows after 0003:\n%s\nwant\n%s", got, want)
	}
	if got := queryString(t, db, "SELECT group_concat(sleep_after_min || backup_every_h || backup_keep, ',') FROM servers"); got != "007,007,007" {
		t.Errorf("settings = %s, want the defaults 0, 0 and 7 for every server", got)
	}
	if got := queryString(t, db, "PRAGMA foreign_keys"); got != "1" {
		t.Errorf("foreign_keys = %s after 0003, want 1", got)
	}

	// The top id is never handed out again.
	mustExecAll(t, db,
		`DELETE FROM servers WHERE id = 3`,
		`INSERT INTO servers (name, node_id, dir, jar, java_path, port, mem_limit_mb) VALUES ('d', 1, '/srv/d', 'd.jar', 'java', 25568, 512)`)
	if got := queryString(t, db, "SELECT id FROM servers WHERE name = 'd'"); got != "4" {
		t.Errorf("new server's id = %s, want 4: id 3 was deleted, not free", got)
	}

	tests := []struct {
		set     string
		wantErr bool
	}{
		{set: "state = 'sleeping'"},
		{set: "sleep_after_min = 1440, backup_every_h = 168, backup_keep = 100"},
		{set: "backup_keep = 1"},
		{set: "sleep_after_min = 1441", wantErr: true},
		{set: "sleep_after_min = -1", wantErr: true},
		{set: "backup_every_h = 169", wantErr: true},
		{set: "backup_every_h = -1", wantErr: true},
		{set: "backup_keep = 0", wantErr: true},
		{set: "backup_keep = 101", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.set, func(t *testing.T) {
			_, err := db.ExecContext(ctx, "UPDATE servers SET "+tt.set+" WHERE id = 1")
			if (err != nil) != tt.wantErr {
				t.Errorf("SET %s: %v, want error %t", tt.set, err, tt.wantErr)
			}
		})
	}
}

func TestMigration0004(t *testing.T) {
	ctx := context.Background()
	db := keysDB(t)
	migrateWith(t, db, "0001_init.sql", "0002_auth.sql", "0003_m4.sql")
	mustExecAll(t, db,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'ana', 'x')`,
		`INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb, state)
			VALUES (1, 'a', 1, '/srv/a', 'a.jar', 'java', 25565, 1024, 'sleeping')`,
		`INSERT INTO server_roles VALUES (1, 1, 'owner')`,
		`INSERT INTO usage VALUES (1, '2026-01-01T00:00:00Z', '2026-01-01T01:00:00Z', 1024)`,
		`INSERT INTO audit_log (user_id, server_id, action) VALUES (1, 1, 'start')`,
	)
	want := dump(t, db)

	migrateWith(t, db, "0001_init.sql", "0002_auth.sql", "0003_m4.sql", "0004_m5.sql")
	if got := dump(t, db); got != want {
		t.Errorf("rows after 0004:\n%s\nwant\n%s", got, want)
	}
	if got := queryString(t, db, "SELECT '[' || loader || game_version || build || ']' FROM servers"); got != "[]" {
		t.Errorf("loader, game version and build = %s, want all empty for a server from before M5", got)
	}

	tests := []struct {
		name    string
		give    string
		wantErr bool
	}{
		{name: "vanilla", give: `UPDATE servers SET loader = 'vanilla', game_version = '26.4', build = ''`},
		{name: "fabric", give: `UPDATE servers SET loader = 'fabric'`},
		{name: "paper", give: `UPDATE servers SET loader = 'paper'`},
		{name: "forge", give: `UPDATE servers SET loader = 'forge'`},
		{name: "neoforge", give: `UPDATE servers SET loader = 'neoforge'`},
		{name: "a jar of its own", give: `UPDATE servers SET loader = ''`},
		{name: "unknown loader", give: `UPDATE servers SET loader = 'quilt'`, wantErr: true},
		{name: "usage of a server that is gone", give: `INSERT INTO deleted_usage VALUES
			(99, 'gone', 'ana', '2026-01-01T00:00:00Z', '2026-01-01T01:00:00Z', 1024)`},
		{name: "a run without an end", give: `INSERT INTO deleted_usage VALUES
			(99, 'gone', 'ana', '2026-01-01T00:00:00Z', NULL, 1024)`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := db.ExecContext(ctx, tt.give); (err != nil) != tt.wantErr {
				t.Errorf("%s: %v, want error %t", tt.give, err, tt.wantErr)
			}
		})
	}
}

func TestMigration0005(t *testing.T) {
	db := keysDB(t)
	before := []string{"0001_init.sql", "0002_auth.sql", "0003_m4.sql", "0004_m5.sql"}
	migrateWith(t, db, before...)
	mustExecAll(t, db,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'ana', 'x')`,
		`INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb, state, loader, game_version, build)
			VALUES (1, 'a', 1, '/srv/a', 'a.jar', 'java', 25565, 1024, 'stopped', 'fabric', '26.4', '7')`,
		`INSERT INTO server_roles VALUES (1, 1, 'owner')`,
		`INSERT INTO usage VALUES (1, '2026-01-01T00:00:00Z', '2026-01-01T01:00:00Z', 1024)`,
		`INSERT INTO audit_log (user_id, server_id, action) VALUES (1, 1, 'start')`,
	)
	want := dump(t, db)
	migrateWith(t, db, append(before, "0005_packs.sql")...)
	if got := dump(t, db); got != want {
		t.Errorf("rows after 0005:\n%s\nwant\n%s", got, want)
	}
	if got := queryString(t, db, "SELECT '[' || pending_pack || ']' FROM servers"); got != "[]" {
		t.Errorf("pending pack = %s, want none for a server from before", got)
	}
}

func TestMigration0006(t *testing.T) {
	db := memDB(t)
	if err := migrate(context.Background(), db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if got := queryString(t, db, "SELECT group_concat(id || ':' || release_check) FROM settings"); got != "1:1" {
		t.Errorf("settings = %s, want one row with the check on", got)
	}
	for name, give := range map[string]string{
		"a second row":        `INSERT INTO settings (id) VALUES (2)`,
		"neither on nor off":  `UPDATE settings SET release_check = 2`,
		"nothing at all":      `UPDATE settings SET release_check = NULL`,
		"the same row, again": `INSERT INTO settings (id) VALUES (1)`,
	} {
		if _, err := db.ExecContext(context.Background(), give); err == nil {
			t.Errorf("%s: %s worked", name, give)
		}
	}
}

// TestMigration0007: a server made of a modpack before it is known to be
// one, from what the audit log says of its creation.
func TestMigration0007(t *testing.T) {
	db := keysDB(t)
	before := []string{"0001_init.sql", "0002_auth.sql", "0003_m4.sql", "0004_m5.sql", "0005_packs.sql", "0006_settings.sql"}
	migrateWith(t, db, before...)
	mustExecAll(t, db, `INSERT INTO users (id, username, password_hash) VALUES (1, 'ana', 'x')`)
	for id, detail := range []string{"fabric 26.3 0.20.1, modpack pVersi01", "fabric 26.3 0.20.1", "paper 26.3 7, modpack ../../a'", "fabric 26.3 0.20.1, modpack pVersi01x"} {
		mustExecAll(t, db,
			fmt.Sprintf(`INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb) VALUES (%d, 's%d', 1, '/srv/%d', 'a.jar', 'java', %d, 1024)`, id+1, id, id, 25565+id),
			fmt.Sprintf(`INSERT INTO audit_log (user_id, server_id, action, detail) VALUES (1, %d, 'server_create', '%s')`, id+1, strings.ReplaceAll(detail, "'", "''")),
			fmt.Sprintf(`INSERT INTO audit_log (user_id, server_id, action, detail) VALUES (1, %d, 'server_command', 'say hi, modpack elsewher')`, id+1),
		)
	}
	mustExecAll(t, db, `INSERT INTO servers (id, name, node_id, dir, jar, java_path, port, mem_limit_mb) VALUES (9, 'own', 1, '/srv/9', 'a.jar', 'java', 25599, 1024)`)
	mustExecAll(t, db, `INSERT INTO server_roles VALUES (1, 1, 'owner')`, `INSERT INTO usage VALUES (1, '2026-01-01T00:00:00Z', '2026-01-01T01:00:00Z', 1024)`)
	want := dump(t, db)

	migrateWith(t, db, append(before, "0007_pack_updates.sql")...)

	if got := dump(t, db); got != want {
		t.Errorf("rows after 0007:\n%s\nwant\n%s", got, want)
	}
	if got := queryString(t, db, "SELECT group_concat(id || ':' || pack || ':' || next_pack, ' ') FROM servers"); got != "1:pVersi01: 2:: 3:: 4:: 9::" {
		t.Errorf("packs = %s, want only the first server's", got)
	}
}

// TestMigration0008: whoever had two-factor login on keeps it, and has no
// recovery codes yet.
func TestMigration0008(t *testing.T) {
	db := keysDB(t)
	before := []string{"0001_init.sql", "0002_auth.sql", "0003_m4.sql", "0004_m5.sql", "0005_packs.sql", "0006_settings.sql", "0007_pack_updates.sql"}
	migrateWith(t, db, before...)
	mustExecAll(t, db, `INSERT INTO users (id, username, password_hash, totp_secret, totp_last_step) VALUES (1, 'ana', 'x', 'S', 7)`)
	migrateWith(t, db, append(before, "0008_recovery_codes.sql")...)
	if got := queryString(t, db, "SELECT totp_secret || totp_last_step || (SELECT count(*) FROM recovery_codes) FROM users"); got != "S70" {
		t.Errorf("secret, step and codes = %s, want S, 7 and 0", got)
	}
}

func TestMigration0011(t *testing.T) {
	const (
		browser = `INSERT INTO push_browsers (user_id, name, endpoint, p256dh, auth, created_at) VALUES `
		key     = `zeroblob(65), zeroblob(16), 'c')`
	)
	tests := []struct {
		name    string
		query   string
		wantErr bool
	}{
		{name: "Telegram", query: `INSERT INTO alert_targets VALUES (1, 'Anna', 'telegram', 'my_bot', '1:a', -5)`},
		{name: "Telegram without a chat", query: `INSERT INTO alert_targets VALUES (1, 'Anna', 'telegram', 'my_bot', '1:a', 0)`, wantErr: true},
		{name: "Telegram without a token", query: `INSERT INTO alert_targets VALUES (1, 'Anna', 'telegram', 'my_bot', '', 5)`, wantErr: true},
		{name: "ntfy", query: `INSERT INTO alert_targets VALUES (1, 'phone', 'ntfy', 'https://ntfy.sh/a', '', 0)`},
		{name: "ntfy with a chat", query: `INSERT INTO alert_targets VALUES (1, 'phone', 'ntfy', 'https://ntfy.sh/a', '', 5)`, wantErr: true},
		{name: "JSON", query: `INSERT INTO alert_targets VALUES (1, 'n8n', 'json', 'https://a.example/', '', 0)`},
		{name: "another kind", query: `INSERT INTO alert_targets VALUES (1, 'x', 'discord', 'https://a.example/', '', 0)`, wantErr: true},
		{name: "no name", query: `INSERT INTO alert_targets VALUES (1, '', 'json', 'https://a.example/', '', 0)`, wantErr: true},
		{name: "a browser", query: browser + `(1, 'phone', 'https://push.example/a', ` + key},
		{name: "a browser twice", query: browser + `(1, 'a', 'https://push.example/a', ` + key + `, (1, 'b', 'https://push.example/a', ` + key, wantErr: true},
		{name: "a browser of nobody", query: browser + `(9, 'phone', 'https://push.example/a', ` + key, wantErr: true},
		{name: "a browser without https", query: browser + `(1, 'phone', 'http://push.example/a', ` + key, wantErr: true},
		{name: "a browser with a short key", query: browser + `(1, 'phone', 'https://push.example/a', zeroblob(64), zeroblob(16), 'c')`, wantErr: true},
		{name: "a push key", query: `UPDATE settings SET push_key = zeroblob(32)`},
		{name: "a push key too short", query: `UPDATE settings SET push_key = zeroblob(31)`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := authDB(t)
			if _, err := db.ExecContext(t.Context(), tt.query); (err != nil) != tt.wantErr {
				t.Errorf("%s: %v, want error %t", tt.query, err, tt.wantErr)
			}
		})
	}
}

func TestMigration0012(t *testing.T) {
	const (
		target = `INSERT INTO offsite_target (id, kind, address, region, folder, username, secret, passphrase, install, keep) VALUES `
		made   = `INSERT INTO offsite_copies (server_id, name, size, copied_at) VALUES `
	)
	tests := []struct {
		name    string
		query   string
		wantErr bool
	}{
		{name: "S3", query: target + `(1, 's3', 'https://a.example', 'garage', 'b', 'k', 's', 'p', 'cblstk-a', 7)`},
		{name: "S3 without a region", query: target + `(1, 's3', 'https://a.example', '', 'b', 'k', 's', 'p', 'cblstk-a', 7)`, wantErr: true},
		{name: "S3 without a bucket", query: target + `(1, 's3', 'https://a.example', 'garage', '', 'k', 's', 'p', 'cblstk-a', 7)`, wantErr: true},
		{name: "SFTP", query: target + `(1, 'sftp', 'a.example:22', '', '/b', 'k', 's', 'p', 'cblstk-a', 7)`},
		{name: "WebDAV", query: target + `(1, 'webdav', 'https://a.example', '', '', 'k', 's', 'p', 'cblstk-a', 7)`},
		{name: "another kind", query: target + `(1, 'ftp', 'a.example', '', '/b', 'k', 's', 'p', 'cblstk-a', 7)`, wantErr: true},
		{name: "a second target", query: target + `(2, 'sftp', 'a.example:22', '', '/b', 'k', 's', 'p', 'cblstk-a', 7)`, wantErr: true},
		{name: "no passphrase", query: target + `(1, 'sftp', 'a.example:22', '', '/b', 'k', 's', '', 'cblstk-a', 7)`, wantErr: true},
		{name: "no folder of its own", query: target + `(1, 'sftp', 'a.example:22', '', '/b', 'k', 's', 'p', '', 7)`, wantErr: true},
		{name: "keep nothing", query: target + `(1, 'sftp', 'a.example:22', '', '/b', 'k', 's', 'p', 'cblstk-a', 0)`, wantErr: true},
		{name: "keep too many", query: target + `(1, 'sftp', 'a.example:22', '', '/b', 'k', 's', 'p', 'cblstk-a', 1001)`, wantErr: true},
		{name: "a copy", query: made + `(1, 'a', 5, 'c')`},
		{name: "a copy twice", query: made + `(1, 'a', 5, 'c'), (1, 'a', 5, 'c')`, wantErr: true},
		{name: "a copy of no server's", query: made + `(9, 'a', 5, 'c')`, wantErr: true},
		{name: "a server that isn't copied", query: `UPDATE servers SET offsite = 0`},
		{name: "a server that is maybe copied", query: `UPDATE servers SET offsite = 2`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := authDB(t)
			if _, err := db.ExecContext(t.Context(), tt.query); (err != nil) != tt.wantErr {
				t.Errorf("%s: %v, want error %t", tt.query, err, tt.wantErr)
			}
		})
	}

	t.Run("a server and its copies", func(t *testing.T) {
		db := authDB(t)
		if got := queryString(t, db, `SELECT offsite FROM servers`); got != "1" {
			t.Errorf("offsite = %s, want it on for every server", got)
		}
		mustExec(t, db, made+`(1, 'a', 5, 'c')`)
		mustExec(t, db, `DELETE FROM servers`)
		if got := queryString(t, db, `SELECT count(*) FROM offsite_copies`); got != "0" {
			t.Errorf("%s copies are known of a server that is gone", got)
		}
	})
}
