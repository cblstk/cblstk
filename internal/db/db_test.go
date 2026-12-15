package db

import (
	"context"
	"database/sql"
	"errors"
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
		{query: "PRAGMA user_version", want: "2"},
		{query: "SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name)", want: "audit_log,nodes,server_roles,servers,sessions,usage,users"},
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
		{name: "unknown state", giveName: "c", state: "sleeping", nodeID: 1, wantErr: true},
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
			wantErr: "foreign key check", wantChild: "2", wantVer: "1",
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
