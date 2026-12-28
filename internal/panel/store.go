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

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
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
	Offsite    bool           // its backups are copied off-site, if a storage is set up
	Software   loaders.Pinned // what cblstk installed; zero for a jar of the server's own
	// PendingPack is the version of the modpack that the server is made of,
	// until it has run; then, and for any other server, "".
	PendingPack modrinth.ID
	// Pack is the version of the modpack that the server was made of, "" for
	// none. It stays through updates: the server's files say which they are
	// of, and only those of a server that was never updated don't.
	Pack modrinth.ID
	// NextPack is the version that its modpack is being updated to, "" for none.
	NextPack modrinth.ID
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
	_, argsFile := s.Software.Files()
	return nodeapi.Server{
		ID: s.ID, Dir: s.Dir, Jar: s.Jar, ArgsFile: argsFile, JavaPath: s.JavaPath,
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
	s.sleep_after_min, s.backup_every_h, s.backup_keep, s.loader, s.game_version, s.build, s.pending_pack, s.pack, s.next_pack, s.offsite, coalesce(r.role, '')
	FROM servers s LEFT JOIN server_roles r ON r.server_id = s.id AND r.user_id = ?1`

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
		&srv.Settings.SleepAfterMin, &srv.Settings.BackupEveryH, &srv.Settings.BackupKeep,
		&srv.Software.Loader, &srv.Software.Game, &srv.Software.Build, &srv.PendingPack, &srv.Pack, &srv.NextPack, &srv.Offsite, &srv.Role); err != nil {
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

// NewServer is a server to add with a jar of its own.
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

// check is one rule a server's values must keep, and the problem if they
// don't.
type check struct {
	ok      bool
	problem string
}

// checks are the rules for what a person chooses of a server.
func (s Server) checks() []check {
	return []check{
		{serverName.MatchString(s.Name), "name must be 1 to 32 characters of a-z, 0-9 and -"},
		{s.JavaPath != "", "java path must not be empty"},
		{!slices.Contains(s.JavaArgs, ""), "java args must not contain empty arguments"},
		{s.Port >= 1 && s.Port <= 65535, "port must be 1 to 65535"},
		{s.MemLimitMB >= MinMemMB && s.MemLimitMB <= MaxMemMB, fmt.Sprintf("memory must be %d to %d MB", MinMemMB, MaxMemMB)},
	}
}

// invalid reports every problem in checks at once, as a ProblemsError, or
// nil.
func invalid(checks []check) error {
	var problems []string
	for _, c := range checks {
		if !c.ok {
			problems = append(problems, c.problem)
		}
	}
	if len(problems) > 0 {
		return &ProblemsError{What: ErrInvalidServer, Problems: problems}
	}
	return nil
}

// inside reports whether dir is an absolute path strictly inside root.
func inside(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && filepath.IsAbs(dir) && rel != "." && filepath.IsLocal(rel)
}

// Add stores a new server on the local node, stopped. It only checks
// values: the panel never touches files, and the runner checks Dir and Jar
// on disk (symlinks resolved) when the server starts.
func (s *Store) Add(ctx context.Context, serversDir string, ns NewServer) (Server, error) {
	srv := Server{
		Name: ns.Name, Dir: filepath.Clean(ns.Dir), Jar: ns.Jar, JavaPath: ns.JavaPath,
		JavaArgs: ns.JavaArgs, Port: ns.Port, MemLimitMB: ns.MemLimitMB,
	}
	if err := invalid(append(srv.checks(),
		check{inside(serversDir, ns.Dir), "dir must be an absolute path inside " + serversDir},
		check{filepath.Base(ns.Jar) == ns.Jar && ns.Jar != "." && ns.Jar != "..", "jar must be a file name inside dir"},
	)); err != nil {
		return Server{}, err
	}
	err := inTx(ctx, s.db, func(tx *sql.Tx) (err error) {
		if srv.ID, err = nextID(ctx, tx); err != nil {
			return err
		}
		return insert(ctx, tx, srv)
	})
	if err != nil {
		return Server{}, fmt.Errorf("add server %s: %w", ns.Name, err)
	}
	return s.Server(ctx, srv.ID)
}

// nextID returns the id of the next server. SQLite remembers the highest one
// ever used, so no id comes back once its server is gone. tx holds the write
// lock, so nobody else gets the same one.
func nextID(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(seq), 0) + 1 FROM sqlite_sequence WHERE name = 'servers'`).Scan(&id)
	return id, err
}

// insert stores srv, whose id is from nextID, unless another server holds
// its name, port or directory.
func insert(ctx context.Context, tx *sql.Tx, srv Server) error {
	if err := (claim{id: srv.ID, name: srv.Name, dir: srv.Dir, port: srv.Port}).free(ctx, tx); err != nil {
		return err
	}
	args, err := encodeArgs(srv.JavaArgs)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO servers (id, name, node_id, dir, jar, java_path, java_args, port, mem_limit_mb, loader, game_version, build, pending_pack, pack)
		VALUES (?, ?, (SELECT id FROM nodes WHERE name = 'local'), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		srv.ID, srv.Name, srv.Dir, srv.Jar, srv.JavaPath, args, srv.Port, srv.MemLimitMB,
		srv.Software.Loader, srv.Software.Game, srv.Software.Build, srv.PendingPack, srv.Pack)
	return err
}

// update stores everything an edit or an install can change of srv. Only
// its first run changes the pending pack, also while an edit goes on.
func update(ctx context.Context, tx *sql.Tx, srv Server) error {
	args, err := encodeArgs(srv.JavaArgs)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE servers SET name = ?, jar = ?, java_path = ?, java_args = ?, port = ?, mem_limit_mb = ?,
		loader = ?, game_version = ?, build = ? WHERE id = ?`,
		srv.Name, srv.Jar, srv.JavaPath, args, srv.Port, srv.MemLimitMB,
		srv.Software.Loader, srv.Software.Game, srv.Software.Build, srv.ID)
	return err
}

// encodeArgs is how Java arguments are stored: JSON, "" for none.
func encodeArgs(args []string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	b, err := json.Marshal(args)
	return string(b), err
}

// claim is what server id holds and no other may. A zero field claims
// nothing.
type claim struct {
	id   int64
	name string
	dir  string // clean and absolute
	port int
}

// free checks that no other stored server holds anything of c.
func (c claim) free(ctx context.Context, tx *sql.Tx) error {
	held, err := claims(ctx, tx)
	if err != nil {
		return err
	}
	for _, other := range held {
		if other.id == c.id {
			continue
		}
		if err := c.clash(other); err != nil {
			return err
		}
	}
	return nil
}

// claims returns what every stored server holds.
func claims(ctx context.Context, tx *sql.Tx) ([]claim, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, dir, port FROM servers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var held []claim
	for rows.Next() {
		var c claim
		if err := rows.Scan(&c.id, &c.name, &c.dir, &c.port); err != nil {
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
