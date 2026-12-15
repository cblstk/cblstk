package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/db/migrations"
)

// ErrSchemaTooNew means the database was migrated by a newer cblstk.
var ErrSchemaTooNew = errors.New("database schema is newer than this cblstk")

// Open opens the database at path, creating it if needed, and migrates it to
// the current schema. The directory must exist.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := ownerOnly(abs); err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db, err := sql.Open("sqlite", dsn(abs))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := migrate(ctx, db, migrations.FS); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open database %s: %w", abs, err)
	}
	return db, nil
}

// ownerOnly creates the database file owner-only before SQLite opens it,
// or makes an existing one owner-only again, with any -wal and -shm files
// left from an earlier run. The database holds password hashes and TOTP
// secrets; SQLite gives new -wal and -shm files the database's mode.
func ownerOnly(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// dsn builds the driver's connection string. Every connection enforces
// foreign keys, uses WAL, waits up to 5s for a lock, and takes the write
// lock when a transaction begins, so two writers never deadlock upgrading.
func dsn(path string) string {
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Set("_txlock", "immediate")
	return (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
}

type migration struct {
	version int
	name    string
	sql     string
}

// keysOffHeader starts a migration that rebuilds a table: it runs with
// foreign keys off, or dropping the old table would cascade into the tables
// that refer to it. SQLite ignores the pragma inside a transaction, so it is
// switched on the migration's own connection, around it.
const keysOffHeader = "-- cblstk: foreign keys off\n"

// keysOff reports whether m runs with foreign keys off.
func (m migration) keysOff() bool { return strings.HasPrefix(m.sql, keysOffHeader) }

var migrationName = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]+\.sql$`)

// loadMigrations reads NNNN_name.sql files numbered 1, 2, 3... with no gaps.
func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	ms := make([]migration, 0, len(entries))
	for _, e := range entries {
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migration %q: name must be NNNN_name.sql", e.Name())
		}
		if v, _ := strconv.Atoi(m[1]); v != len(ms)+1 {
			return nil, fmt.Errorf("migration %q: want version %d", e.Name(), len(ms)+1)
		}
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("migration %q: %w", e.Name(), err)
		}
		ms = append(ms, migration{version: len(ms) + 1, name: e.Name(), sql: string(body)})
	}
	return ms, nil
}

// migrate applies every migration the database has not seen, each in its
// own transaction together with the new PRAGMA user_version.
func migrate(ctx context.Context, db *sql.DB, fsys fs.FS) error {
	ms, err := loadMigrations(fsys)
	if err != nil {
		return err
	}
	var current int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if current > len(ms) {
		return fmt.Errorf("%w: database is at version %d, this build knows %d", ErrSchemaTooNew, current, len(ms))
	}
	for _, m := range ms[current:] {
		if err := apply(ctx, db, m); err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
	}
	return nil
}

// apply runs one migration on a connection of its own, with foreign keys
// off if it asks for that, and on again before the connection returns to
// the pool.
func apply(ctx context.Context, db *sql.DB, m migration) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if !m.keysOff() {
		return applyTx(ctx, conn, m)
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	err = applyTx(ctx, conn, m)
	// If this fails, so does Open, which closes every connection.
	_, onErr := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON")
	return errors.Join(err, onErr)
}

// applyTx runs one migration unless another process applied it first: the
// version is read again inside the (immediate) transaction. Before it
// commits, every foreign key must hold, which a migration run with keys off
// could have broken.
func applyTx(ctx context.Context, conn *sql.Conn, m migration) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	var current int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	if current >= m.version {
		return nil
	}
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return err
	}
	if err := checkKeys(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", m.version)); err != nil {
		return err
	}
	return tx.Commit()
}

// checkKeys fails if any foreign key does not hold.
func checkKeys(ctx context.Context, tx *sql.Tx) error {
	var table string
	var rowid sql.NullInt64
	var parent string
	var fk int
	err := tx.QueryRowContext(ctx, "PRAGMA foreign_key_check").Scan(&table, &rowid, &parent, &fk)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("foreign key check: %w", err)
	}
	return fmt.Errorf("foreign key check: a row of %s refers to a missing %s", table, parent)
}
