package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// ErrNotFound means the panel has no server with that id.
var ErrNotFound = errors.New("server not found")

// ErrInvalidServer means a new server failed validation.
var ErrInvalidServer = errors.New("invalid server")

// ErrNameTaken means another server already has that name.
var ErrNameTaken = errors.New("server name already taken")

// ErrPortTaken means another server already has that port.
var ErrPortTaken = errors.New("server port already taken")

// ErrDirTaken means another server's directory is, contains or is inside
// that directory: deleting one of the two would delete files of the other.
var ErrDirTaken = errors.New("server directory already taken")

// Memory limits for a server, in MB.
const (
	MinMemMB = 512
	MaxMemMB = 65536
)

// Server is a server as the panel stores it.
type Server struct {
	ID         int64
	Name       string
	Dir        string
	Jar        string
	JavaPath   string
	JavaArgs   []string
	Port       int
	MemLimitMB int
	State      nodeapi.State
	Settings   ServerSettings
	// Role is the asking user's role on the server, "" for none: admins
	// and the command line see servers without one.
	Role Role
}

// ServerSettings are what an owner sets of a server's sleep and backups.
type ServerSettings struct {
	SleepAfterMin int // minutes without players before it sleeps; 0 for never
	BackupEveryH  int // hours between scheduled backups; 0 for none
	BackupKeep    int // how many scheduled backups are kept
}

// spec is what the node needs to run s.
func (s Server) spec() nodeapi.Server {
	return nodeapi.Server{
		ID: s.ID, Dir: s.Dir, Jar: s.Jar, JavaPath: s.JavaPath,
		JavaArgs: s.JavaArgs, MemLimitMB: s.MemLimitMB, Port: s.Port,
		SleepAfter: time.Duration(s.Settings.SleepAfterMin) * time.Minute,
	}
}

// Store reads and writes server records. It never talks to a node, so the
// CLI can use it while cblstk all runs.
type Store struct {
	db *sql.DB
}

// NewStore returns a store on db.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// serverSelect reads servers with user ?1's role on each.
const serverSelect = `SELECT s.id, s.name, s.dir, s.jar, s.java_path, s.java_args, s.port, s.mem_limit_mb, s.state,
	s.sleep_after_min, s.backup_every_h, s.backup_keep, coalesce(r.role, '') FROM servers s LEFT JOIN server_roles r ON r.server_id = s.id AND r.user_id = ?1`

// Servers returns every server, by name.
func (s *Store) Servers(ctx context.Context) ([]Server, error) {
	return s.servers(ctx, CLI)
}

// Server returns server id, or ErrNotFound.
func (s *Store) Server(ctx context.Context, id int64) (Server, error) {
	return s.server(ctx, CLI, id)
}

// servers returns, by name, the servers by has a role on, or every server
// for an admin, each with by's role.
func (s *Store) servers(ctx context.Context, by Actor) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, serverSelect+` WHERE ?2 OR r.role IS NOT NULL ORDER BY s.name`, by.UserID, by.Admin)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	defer rows.Close()
	var list []Server
	for rows.Next() {
		srv, err := scanServer(rows)
		if err != nil {
			return nil, fmt.Errorf("list servers: %w", err)
		}
		list = append(list, srv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	return list, nil
}

// server returns server id with by's role on it, or ErrNotFound if there
// is no such server. It does not check that by may see it.
func (s *Store) server(ctx context.Context, by Actor, id int64) (Server, error) {
	srv, err := scanServer(s.db.QueryRowContext(ctx, serverSelect+` WHERE s.id = ?2`, by.UserID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Server{}, fmt.Errorf("server %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Server{}, fmt.Errorf("server %d: %w", id, err)
	}
	return srv, nil
}

func scanServer(row interface{ Scan(dest ...any) error }) (Server, error) {
	var srv Server
	var args, state string
	if err := row.Scan(&srv.ID, &srv.Name, &srv.Dir, &srv.Jar, &srv.JavaPath, &args, &srv.Port, &srv.MemLimitMB, &state,
		&srv.Settings.SleepAfterMin, &srv.Settings.BackupEveryH, &srv.Settings.BackupKeep, &srv.Role); err != nil {
		return Server{}, err
	}
	srv.State = nodeapi.State(state)
	if args != "" {
		if err := json.Unmarshal([]byte(args), &srv.JavaArgs); err != nil {
			return Server{}, fmt.Errorf("server %d java_args: %w", srv.ID, err)
		}
	}
	return srv, nil
}

// NewServer is a server to add.
type NewServer struct {
	Name       string
	Dir        string // absolute, inside the servers directory
	Jar        string // file name inside Dir
	JavaPath   string
	JavaArgs   []string
	Port       int
	MemLimitMB int
}

var serverName = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// validate reports every problem with ns at once. It only checks values:
// the panel never touches files, and the runner checks Dir and Jar on disk
// (symlinks resolved) when the server starts.
func (ns NewServer) validate(serversDir string) error {
	checks := []struct {
		ok      bool
		problem string
	}{
		{serverName.MatchString(ns.Name), "name must be 1 to 32 characters of a-z, 0-9 and -"},
		{inside(serversDir, ns.Dir), "dir must be an absolute path inside " + serversDir},
		{filepath.Base(ns.Jar) == ns.Jar && ns.Jar != "." && ns.Jar != "..", "jar must be a file name inside dir"},
		{ns.JavaPath != "", "java path must not be empty"},
		{!slices.Contains(ns.JavaArgs, ""), "java args must not contain empty arguments"},
		{ns.Port >= 1 && ns.Port <= 65535, "port must be 1 to 65535"},
		{ns.MemLimitMB >= MinMemMB && ns.MemLimitMB <= MaxMemMB, fmt.Sprintf("memory must be %d to %d MB", MinMemMB, MaxMemMB)},
	}
	var problems []error
	for _, c := range checks {
		if !c.ok {
			problems = append(problems, errors.New(c.problem))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %w", ErrInvalidServer, errors.Join(problems...))
	}
	return nil
}

// inside reports whether dir is an absolute path strictly inside root.
func inside(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && filepath.IsAbs(dir) && rel != "." && filepath.IsLocal(rel)
}

// Add stores a new server on the local node, stopped.
func (s *Store) Add(ctx context.Context, serversDir string, ns NewServer) (Server, error) {
	if err := ns.validate(serversDir); err != nil {
		return Server{}, err
	}
	args := ""
	if len(ns.JavaArgs) > 0 {
		b, err := json.Marshal(ns.JavaArgs)
		if err != nil {
			return Server{}, fmt.Errorf("add server %s: %w", ns.Name, err)
		}
		args = string(b)
	}
	id, err := s.insert(ctx, ns, args)
	if err != nil {
		return Server{}, fmt.Errorf("add server %s: %w", ns.Name, err)
	}
	return s.Server(ctx, id)
}

// insert adds ns, whose Java arguments are args, and returns its id. The
// id means nothing with an error.
func (s *Store) insert(ctx context.Context, ns NewServer, args string) (int64, error) {
	var id int64
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		held, err := claims(ctx, tx)
		if err != nil {
			return err
		}
		mine := claim{name: ns.Name, dir: filepath.Clean(ns.Dir), port: ns.Port}
		for _, other := range held {
			if err := mine.clash(other); err != nil {
				return err
			}
		}
		return tx.QueryRowContext(ctx, `INSERT INTO servers (name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb)
			VALUES (?, (SELECT id FROM nodes WHERE name = 'local'), ?, ?, ?, ?, ?, ?) RETURNING id`,
			mine.name, mine.dir, ns.Jar, ns.JavaPath, args, mine.port, ns.MemLimitMB).Scan(&id)
	})
	return id, err
}

// claim is what one server holds and no other may.
type claim struct {
	name string
	dir  string // clean and absolute
	port int
}

// claims returns what every stored server holds.
func claims(ctx context.Context, tx *sql.Tx) ([]claim, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, dir, port FROM servers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var held []claim
	for rows.Next() {
		var c claim
		if err := rows.Scan(&c.name, &c.dir, &c.port); err != nil {
			return nil, err
		}
		held = append(held, c)
	}
	return held, rows.Err()
}

// clash says what of c the other server already holds, or nil.
func (c claim) clash(other claim) error {
	switch {
	case c.name == other.name:
		return ErrNameTaken
	case c.port == other.port:
		return fmt.Errorf("%w: server %s has port %d", ErrPortTaken, other.name, other.port)
	case overlap(c.dir, other.dir):
		return fmt.Errorf("%w: server %s has %s", ErrDirTaken, other.name, other.dir)
	}
	return nil
}

// overlap reports whether one of two directories is or contains the other.
func overlap(a, b string) bool {
	return a == b || inside(a, b) || inside(b, a)
}
