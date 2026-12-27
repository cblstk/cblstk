package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// timeFormat is how times are stored: UTC with milliseconds, the same shape
// as the schema's created_at default.
const timeFormat = "2006-01-02T15:04:05.000Z"

// Service is the panel's backend for the UI. It is the only writer of
// server state and usage rows: it records what the node reports.
type Service struct {
	*Store
	db         *sql.DB
	node       nodeapi.API
	serversDir string
	loaders    Loaders
	modrinth   *modrinth.Client
	releases   *releaseWatch
	alerts     *alerts
	offsite    *offsiteState
	locks      serverLocks
	log        *slog.Logger
	background context.Context // ends when the service does; for what outlives a request
	watching   context.Context // ends when the last state change is recorded; for alerts on their way
	tasks      sync.WaitGroup  // what goes on in background
	awaited    sync.Map        // the ids of servers whose modpack awaitPack waits for
	done       chan struct{}
	now        func() time.Time // the clock, for this month's hours
	packPoll   time.Duration    // how often it asks if a modpack is updated
}

// Options are what a Service needs besides its database and node.
type Options struct {
	Servers  string       // the directory, absolute, that every server's is in
	Loaders  Loaders      // where versions and downloads are looked up
	Releases ReleaseCheck // how it finds out about a new cblstk, if it does
	Log      *slog.Logger
}

// New reconciles the stored state with a node that has just started, then
// records the node's state changes until ctx ends; Done closes after that.
//
// It watches before it reconciles: a change the node makes in between, such
// as a server it took back becoming running, waits in the watch and is
// recorded after the reconcile.
func New(ctx context.Context, db *sql.DB, node nodeapi.API, opts Options) (*Service, error) {
	var checkReleases bool
	if err := db.QueryRowContext(ctx, `SELECT release_check FROM settings`).Scan(&checkReleases); err != nil {
		return nil, fmt.Errorf("read the settings: %w", err)
	}
	s := &Service{
		Store: NewStore(db), db: db, node: node, serversDir: opts.Servers, loaders: opts.Loaders, modrinth: modrinth.NewClient(),
		releases: newReleaseWatch(opts.Releases, checkReleases, opts.Log), alerts: newAlerts(alert.NewClient(), opts.Log), offsite: newOffsiteState(ctx),
		log: opts.Log, background: ctx, done: make(chan struct{}), now: time.Now, packPoll: time.Second,
	}
	watchCtx, cancel := context.WithCancel(ctx)
	s.watching = watchCtx
	events := node.Watch(watchCtx)
	if err := s.reconcile(ctx); err != nil {
		cancel()
		return nil, err
	}
	go func() {
		defer close(s.done)
		s.consume(ctx, events)
		cancel()
		s.tasks.Wait()
	}()
	return s, nil
}

// Done closes once the service has stopped recording state changes, and what
// it does in the background.
func (s *Service) Done() <-chan struct{} { return s.done }

// reconcile makes the stored state match what the node runs. A server the
// node runs keeps its state as the node has it, and its open usage row; one
// opens from now if it has none. Every other server that was active becomes
// stopped and its usage row is closed: under the process runner, servers die
// with cblstk and the node runs nothing. Then the node gets the spec of
// every server it knows, and a server that slept sleeps again.
func (s *Service) reconcile(ctx context.Context) error {
	list, err := s.node.ListServers(ctx)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	live := activeServers(list)
	now := time.Now().UTC().Format(timeFormat)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	if err := stopTheRest(ctx, tx, live, now); err != nil {
		return err
	}
	if err := keepLive(ctx, tx, live, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	s.handOver(ctx, list)
	return nil
}

// handOver hands the node, which knows the servers in list, the spec of
// each server it knows, and puts back to sleep each server that slept and
// that it does not keep asleep. One that cannot sleep is stopped. If the
// servers cannot be read, the node runs on without: that is logged, and
// never keeps cblstk from starting.
func (s *Service) handOver(ctx context.Context, list []nodeapi.Status) {
	servers, err := s.Store.Servers(ctx)
	if err != nil {
		s.log.Error("hand the node its servers; sleeping servers stay awake", "err", err)
		return
	}
	known := make(map[int64]nodeapi.State, len(list))
	for _, st := range list {
		known[st.ServerID] = st.State
	}
	for _, srv := range servers {
		state, ok := known[srv.ID]
		switch {
		case srv.State == nodeapi.StateSleeping && state != nodeapi.StateSleeping:
			s.sleepAgain(ctx, srv)
		case ok:
			if err := s.node.UpdateServer(ctx, srv.spec()); err != nil {
				s.log.Warn("hand the node a server's spec", "server_id", srv.ID, "err", err)
			}
		}
	}
}

// sleepAgain puts srv, which slept, back to sleep, or records it stopped.
func (s *Service) sleepAgain(ctx context.Context, srv Server) {
	err := s.node.SleepServer(ctx, srv.spec())
	if err == nil {
		return
	}
	s.log.Warn("put a server back to sleep; it is stopped", "server_id", srv.ID, "err", err)
	if _, err := s.db.ExecContext(ctx, `UPDATE servers SET state = ? WHERE id = ? AND state = ?`,
		nodeapi.StateStopped, srv.ID, nodeapi.StateSleeping); err != nil {
		s.log.Error("record a server stopped", "server_id", srv.ID, "err", err)
	}
}

// stopTheRest marks every active server not in live as stopped and closes
// every open usage row but theirs. Stopped, crashed and sleeping servers
// keep their state.
func stopTheRest(ctx context.Context, tx *sql.Tx, live map[int64]nodeapi.State, now string) error {
	// [], never null: json_each(null) is one NULL row, and NOT IN a NULL
	// matches nothing.
	ids, err := json.Marshal(slices.AppendSeq([]int64{}, maps.Keys(live)))
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE servers SET state = ?
		WHERE state NOT IN (?, ?, ?) AND id NOT IN (SELECT value FROM json_each(?))`,
		nodeapi.StateStopped, nodeapi.StateStopped, nodeapi.StateCrashed, nodeapi.StateSleeping, string(ids)); err != nil {
		return fmt.Errorf("reconcile servers: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE usage SET stopped_at = ?
		WHERE stopped_at IS NULL AND server_id NOT IN (SELECT value FROM json_each(?))`, now, string(ids)); err != nil {
		return fmt.Errorf("reconcile usage: %w", err)
	}
	return nil
}

// keepLive gives each server in live the node's state, and a usage row
// open from now if it has none.
func keepLive(ctx context.Context, tx *sql.Tx, live map[int64]nodeapi.State, now string) error {
	for id, state := range live {
		if err := setState(ctx, tx, id, state); err != nil {
			return fmt.Errorf("reconcile server %d: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage (server_id, started_at, mem_limit_mb)
			SELECT id, ?, mem_limit_mb FROM servers
			WHERE id = ? AND NOT EXISTS (SELECT 1 FROM usage WHERE server_id = ? AND stopped_at IS NULL)`,
			now, id, id); err != nil {
			return fmt.Errorf("reconcile usage of server %d: %w", id, err)
		}
	}
	return nil
}

// setState stores that server id is in state. One that runs has its modpack,
// so it waits for none.
func setState(ctx context.Context, tx *sql.Tx, id int64, state nodeapi.State) error {
	_, err := tx.ExecContext(ctx, `UPDATE servers SET state = ?, pending_pack = iif(?, '', pending_pack) WHERE id = ?`,
		state, state == nodeapi.StateRunning, id)
	return err
}

// activeServers returns the state of every server in list that has a
// process, by ID.
func activeServers(list []nodeapi.Status) map[int64]nodeapi.State {
	live := map[int64]nodeapi.State{}
	for _, st := range list {
		if st.State.Active() {
			live[st.ServerID] = st.State
		}
	}
	return live
}

// consume records state changes one at a time, in order, and reports them.
func (s *Service) consume(ctx context.Context, events <-chan nodeapi.StateEvent) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			// A change already received is recorded even during shutdown.
			ctx := context.WithoutCancel(ctx)
			if err := s.record(ctx, ev); err != nil {
				s.log.Error("record state change", "server_id", ev.ServerID, "to", ev.To, "err", err)
			}
			s.reportState(ctx, ev)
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
	if err := setState(ctx, tx, ev.ServerID, ev.To); err != nil {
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

// Servers lists, by name, the servers by has a role on (every server for
// an admin), each with its current state (see Server) and by's role.
func (s *Service) Servers(ctx context.Context, by Actor) ([]Server, error) {
	list, err := s.servers(ctx, by)
	if err != nil {
		return nil, err
	}
	live := s.liveStates(ctx)
	for i := range list {
		if st, ok := live[list[i].ID]; ok {
			list[i].State = st
		}
	}
	return list, nil
}

// Server returns server id with its current state and by's role, for a
// viewer or better (see allow). The state is the node's while the node
// knows the server, else the recorded one: the database records a change
// only when the consumer gets to its event, so a page rendered right after
// Start would otherwise still show the old state.
func (s *Service) Server(ctx context.Context, by Actor, id int64) (Server, error) {
	return s.allowed(ctx, by, id, RoleViewer)
}

// allowed returns server id as Server does, if by holds at least min on it.
func (s *Service) allowed(ctx context.Context, by Actor, id int64, min Role) (Server, error) {
	srv, err := s.server(ctx, by, id)
	if err != nil {
		return Server{}, err
	}
	if err := allow(by, srv.Role, min); err != nil {
		return Server{}, fmt.Errorf("server %d: %w", id, err)
	}
	if st, ok := s.liveStates(ctx)[id]; ok {
		srv.State = st
	}
	return srv, nil
}

// liveStates asks the node for the state of every server it knows. If the
// node cannot answer, callers fall back to the recorded states.
func (s *Service) liveStates(ctx context.Context) map[int64]nodeapi.State {
	list, err := s.node.ListServers(ctx)
	if err != nil {
		s.log.Warn("list node servers; showing recorded states", "err", err)
		return nil
	}
	states := make(map[int64]nodeapi.State, len(list))
	for _, st := range list {
		states[st.ServerID] = st.State
	}
	return states
}

// Start asks the node to start server id with its stored spec. by needs
// operator or better.
func (s *Service) Start(ctx context.Context, by Actor, id int64) error {
	return s.alone(ctx, by, id, RoleOperator, func(srv Server) error {
		if err := s.settled(ctx, srv); err != nil {
			return fmt.Errorf("start server %d: %w", id, err)
		}
		if err := s.node.StartServer(ctx, srv.spec()); err != nil {
			return fmt.Errorf("start server %d: %w", id, err)
		}
		s.audit(ctx, by, id, "server_start", "")
		return nil
	})
}

// Stop asks the node to stop server id. by needs operator or better.
func (s *Service) Stop(ctx context.Context, by Actor, id int64) error {
	if _, err := s.allowed(ctx, by, id, RoleOperator); err != nil {
		return err
	}
	if err := s.node.StopServer(ctx, id); err != nil {
		return fmt.Errorf("stop server %d: %w", id, err)
	}
	s.audit(ctx, by, id, "server_stop", "")
	return nil
}

// SendCommand sends one console command to server id. by needs operator
// or better.
func (s *Service) SendCommand(ctx context.Context, by Actor, id int64, cmd string) error {
	if _, err := s.allowed(ctx, by, id, RoleOperator); err != nil {
		return err
	}
	if err := s.node.SendCommand(ctx, id, cmd); err != nil {
		return fmt.Errorf("send command to server %d: %w", id, err)
	}
	s.audit(ctx, by, id, "server_command", cmd)
	return nil
}

// audit writes the audit row for what by did on server id. The action
// has already happened, so a failure is logged rather than returned, and
// whoever asked can't keep it out of the log by leaving.
func (s *Service) audit(ctx context.Context, by Actor, id int64, action, detail string) {
	ctx = context.WithoutCancel(ctx)
	err := inTx(ctx, s.db, func(tx *sql.Tx) error { return auditOn(ctx, tx, by, id, action, detail) })
	if err != nil {
		s.log.Error("record server action", "action", action, "server_id", id, "err", err)
	}
}

// Console returns server id's recent console output and a channel of live
// output that closes when ctx ends or the server exits. A server the node
// has never run has an empty console and a closed channel. by needs viewer
// or better.
func (s *Service) Console(ctx context.Context, by Actor, id int64) (history []byte, live <-chan []byte, err error) {
	if _, err := s.Server(ctx, by, id); err != nil {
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
