package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// ErrNotFound means the panel has no server with that id.
var ErrNotFound = errors.New("server not found")

// timeFormat is how times are stored: UTC with milliseconds, the same shape
// as the schema's created_at default.
const timeFormat = "2006-01-02T15:04:05.000Z"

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
}

// spec is what the node needs to run s.
func (s Server) spec() nodeapi.Server {
	return nodeapi.Server{
		ID: s.ID, Dir: s.Dir, Jar: s.Jar, JavaPath: s.JavaPath,
		JavaArgs: s.JavaArgs, MemLimitMB: s.MemLimitMB,
	}
}

// Service is the panel's backend for the UI. It is the only writer of
// server state and usage rows: it records what the node reports.
type Service struct {
	db   *sql.DB
	node nodeapi.API
	log  *slog.Logger
	done chan struct{}
}

// New reconciles the stored state with a node that has just started, then
// records the node's state changes until ctx ends; Done closes after that.
func New(ctx context.Context, db *sql.DB, node nodeapi.API, log *slog.Logger) (*Service, error) {
	s := &Service{db: db, node: node, log: log, done: make(chan struct{})}
	if err := s.reconcile(ctx); err != nil {
		return nil, err
	}
	go s.consume(ctx, node.Watch(ctx))
	return s, nil
}

// Done closes once the service has stopped recording state changes.
func (s *Service) Done() <-chan struct{} { return s.done }

// reconcile marks every server that was active as stopped and closes its
// usage row. The process runner's servers die with cblstk, so a fresh node
// runs nothing. The systemd runner (M3) will ask the node instead.
func (s *Service) reconcile(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	if _, err := tx.ExecContext(ctx, `UPDATE servers SET state = ? WHERE state NOT IN (?, ?)`,
		nodeapi.StateStopped, nodeapi.StateStopped, nodeapi.StateCrashed); err != nil {
		return fmt.Errorf("reconcile servers: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage SET stopped_at = ? WHERE stopped_at IS NULL`,
		time.Now().UTC().Format(timeFormat)); err != nil {
		return fmt.Errorf("reconcile usage: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	return nil
}

// consume records state changes one at a time, in order.
func (s *Service) consume(ctx context.Context, events <-chan nodeapi.StateEvent) {
	defer close(s.done)
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			// A change already received is recorded even during shutdown.
			if err := s.record(context.WithoutCancel(ctx), ev); err != nil {
				s.log.Error("record state change", "server_id", ev.ServerID, "to", ev.To, "err", err)
			}
		}
	}
}

// record stores one state change: the new state, a usage row opened on
// starting, and the open usage row closed on stopped or crashed.
func (s *Service) record(ctx context.Context, ev nodeapi.StateEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	if _, err := tx.ExecContext(ctx, `UPDATE servers SET state = ? WHERE id = ?`, ev.To, ev.ServerID); err != nil {
		return err
	}
	at := ev.At.UTC().Format(timeFormat)
	switch {
	case ev.To == nodeapi.StateStarting:
		_, err = tx.ExecContext(ctx, `INSERT INTO usage (server_id, started_at, mem_limit_mb)
			VALUES (?, ?, (SELECT mem_limit_mb FROM servers WHERE id = ?))`, ev.ServerID, at, ev.ServerID)
	case !ev.To.Active():
		_, err = tx.ExecContext(ctx, `UPDATE usage SET stopped_at = ? WHERE server_id = ? AND stopped_at IS NULL`, at, ev.ServerID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

const serverColumns = `id, name, dir, jar, java_path, java_args, port, mem_limit_mb, state`

// Servers returns every server, by name.
func (s *Service) Servers(ctx context.Context) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serverColumns+` FROM servers ORDER BY name`)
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

// Server returns server id, or ErrNotFound.
func (s *Service) Server(ctx context.Context, id int64) (Server, error) {
	srv, err := scanServer(s.db.QueryRowContext(ctx, `SELECT `+serverColumns+` FROM servers WHERE id = ?`, id))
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
	if err := row.Scan(&srv.ID, &srv.Name, &srv.Dir, &srv.Jar, &srv.JavaPath, &args, &srv.Port, &srv.MemLimitMB, &state); err != nil {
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

// Start asks the node to start server id with its stored spec.
func (s *Service) Start(ctx context.Context, id int64) error {
	srv, err := s.Server(ctx, id)
	if err != nil {
		return err
	}
	if err := s.node.StartServer(ctx, srv.spec()); err != nil {
		return fmt.Errorf("start server %d: %w", id, err)
	}
	return nil
}

// Stop asks the node to stop server id.
func (s *Service) Stop(ctx context.Context, id int64) error {
	if _, err := s.Server(ctx, id); err != nil {
		return err
	}
	if err := s.node.StopServer(ctx, id); err != nil {
		return fmt.Errorf("stop server %d: %w", id, err)
	}
	return nil
}

// SendCommand sends one console command to server id.
func (s *Service) SendCommand(ctx context.Context, id int64, cmd string) error {
	if _, err := s.Server(ctx, id); err != nil {
		return err
	}
	if err := s.node.SendCommand(ctx, id, cmd); err != nil {
		return fmt.Errorf("send command to server %d: %w", id, err)
	}
	return nil
}

// Console returns server id's recent console output and a channel of live
// output that closes when ctx ends or the server exits. A server the node
// has never run has an empty console and a closed channel.
func (s *Service) Console(ctx context.Context, id int64) (history []byte, live <-chan []byte, err error) {
	if _, err := s.Server(ctx, id); err != nil {
		return nil, nil, err
	}
	history, live, err = s.node.StreamConsole(ctx, id)
	if errors.Is(err, nodeapi.ErrUnknownServer) {
		closed := make(chan []byte)
		close(closed)
		return nil, closed, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("console of server %d: %w", id, err)
	}
	return history, live, nil
}
