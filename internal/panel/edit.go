package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

var (
	// ErrNotStopped means a change that needs a stopped or crashed server.
	ErrNotStopped = errors.New("the server must be stopped first")
	// ErrNotNewer means an upgrade to what a server has already, or to
	// something older: Minecraft can't load a world a newer version saved.
	ErrNotNewer = errors.New("that is not newer than what the server has")
	// ErrOwnJar means a server was added with a jar of its own, which
	// cblstk can't install or upgrade.
	ErrOwnJar = errors.New("the server has a jar of its own")
	// ErrPackPending means an upgrade of a server that is made of a modpack
	// and has not run yet: there may be no more than half the pack.
	ErrPackPending = errors.New("the server has to run once with its modpack first")
)

// Edit is a change to a server: nil leaves a value as it is.
type Edit struct {
	// For owners.
	Name *string
	Game *string // upgrade to the loader's current build for this Minecraft version
	// AcceptUnstable upgrades to a build that is not stable when there is no
	// other. Alone it changes nothing.
	AcceptUnstable bool

	// For admins: the machine's memory and ports, and what runs on it.
	JavaPath   *string
	JavaArgs   *[]string
	Port       *int
	MemLimitMB *int
}

// allowed reports whether by, who owns the server, may make e.
func (e Edit) allowed(by Actor) bool {
	return by.Admin || e.JavaPath == nil && e.JavaArgs == nil && e.Port == nil && e.MemLimitMB == nil
}

// apply returns srv with e's values, except the version, which has to be
// looked up.
func (e Edit) apply(srv Server) Server {
	set(&srv.Name, e.Name)
	set(&srv.JavaPath, e.JavaPath)
	set(&srv.JavaArgs, e.JavaArgs)
	set(&srv.Port, e.Port)
	set(&srv.MemLimitMB, e.MemLimitMB)
	return srv
}

func set[T any](dst, v *T) {
	if v != nil {
		*dst = *v
	}
}

// changes says, for the audit log, what differs between two versions of a
// server.
func changes(from, to Server) []string {
	var list []string
	add := func(changed bool, format string, args ...any) {
		if changed {
			list = append(list, fmt.Sprintf(format, args...))
		}
	}
	add(from.Name != to.Name, "name %s to %s", from.Name, to.Name)
	add(from.JavaPath != to.JavaPath, "java %s to %s", from.JavaPath, to.JavaPath)
	add(!slices.Equal(from.JavaArgs, to.JavaArgs), "java arguments")
	add(from.Port != to.Port, "port %d to %d", from.Port, to.Port)
	add(from.MemLimitMB != to.MemLimitMB, "memory %d to %d MB", from.MemLimitMB, to.MemLimitMB)
	add(from.Software != to.Software, "software %s to %s", from.Software, to.Software)
	return list
}

// Edit changes server id, all of e or nothing. A rename works in any state;
// everything else needs a stopped or crashed server, so the node never runs
// one with values the panel no longer has. An upgrade is installed by the
// node; if the node refuses, the change stands and RetryInstall installs it.
// by needs owner, or admin for the machine's values.
func (s *Service) Edit(ctx context.Context, by Actor, id int64, e Edit) error {
	err := s.alone(ctx, by, id, RoleOwner, func(from Server) error {
		if !e.allowed(by) {
			return ErrForbidden
		}
		to := e.apply(from)
		if err := invalid(to.checks()); err != nil {
			return err
		}
		if e.Game != nil {
			return s.upgrade(ctx, by, from, to, e)
		}
		renamed := from
		renamed.Name = to.Name
		if len(changes(renamed, to)) > 0 && !editable(from.State) {
			return ErrNotStopped
		}
		return s.storeEdit(ctx, by, from, to)
	})
	if err != nil {
		return fmt.Errorf("edit server %d: %w", id, err)
	}
	return nil
}

// upgrade stores to, with its loader's build for e.Game, and has the node
// install that. It must be newer than what from has, and stable unless e
// accepts what is not.
func (s *Service) upgrade(ctx context.Context, by Actor, from, to Server, e Edit) error {
	if err := s.installable(ctx, to); err != nil {
		return err
	}
	if from.PendingPack != "" {
		return ErrPackPending
	}
	r, err := s.loaders.Resolve(ctx, to.Software.Loader, *e.Game)
	if err != nil {
		return sourceError(err)
	}
	to.Software, to.Jar = r.Pinned, r.Download.File()
	newer, err := s.loaders.Newer(ctx, from.Software, to.Software)
	if err != nil {
		return sourceError(err)
	}
	if !newer {
		return fmt.Errorf("%w: %s", ErrNotNewer, from.Software)
	}
	if err := acceptable(r, e.AcceptUnstable); err != nil {
		return err
	}
	if err := s.storeEdit(ctx, by, from, to); err != nil {
		return err
	}
	return s.install(ctx, to, software{Resolved: r})
}

// RetryInstall installs server id's software again, stopped or crashed: the
// loader's current build for the Minecraft version it has, stable or not:
// whoever chose the version accepted that. A server that waits for its
// modpack gets that, with the very build it was to have. by needs owner or
// better.
func (s *Service) RetryInstall(ctx context.Context, by Actor, id int64) error {
	err := s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		if err := s.installable(ctx, srv); err != nil {
			return err
		}
		in, err := s.again(ctx, srv)
		if err != nil {
			return err
		}
		srv.Software, srv.Jar = in.Pinned, in.Download.File()
		if err := inTx(ctx, s.db, func(tx *sql.Tx) error {
			if err := update(ctx, tx, srv); err != nil {
				return err
			}
			return auditOn(ctx, tx, by, id, "server_install", in.String())
		}); err != nil {
			return err
		}
		return s.install(ctx, srv, in)
	})
	if err != nil {
		return fmt.Errorf("install server %d: %w", id, err)
	}
	return nil
}

// again looks up what to install on srv another time.
func (s *Service) again(ctx context.Context, srv Server) (software, error) {
	if srv.PendingPack == "" {
		r, err := s.loaders.Resolve(ctx, srv.Software.Loader, srv.Software.Game)
		return software{Resolved: r}, sourceError(err)
	}
	_, in, err := s.pack(ctx, srv.PendingPack, srv.Software.Build)
	return in, err
}

// installable returns why srv can't be installed now, if so: it needs a
// loader, to be stopped, no task, and no half-updated modpack.
func (s *Service) installable(ctx context.Context, srv Server) error {
	if srv.Software.Loader == "" {
		return ErrOwnJar
	}
	if !editable(srv.State) {
		return ErrNotStopped
	}
	b, err := s.node.Backups(ctx, srv.ID)
	if err != nil {
		return err
	}
	if b.Task != nodeapi.TaskNone {
		return nodeapi.ErrBusy
	}
	return s.settled(ctx, srv)
}

// editable reports whether a server in state st can be changed: it has no
// process, and the node does not hold its port.
func editable(st nodeapi.State) bool {
	return st == nodeapi.StateStopped || st == nodeapi.StateCrashed
}

// Upgrades returns the Minecraft versions server id can be upgraded to,
// newest first: the ones after its own, and its own, for a later build.
// There are none for a server with a jar of its own. by needs owner or
// better.
func (s *Service) Upgrades(ctx context.Context, by Actor, id int64) ([]string, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil || srv.Software.Loader == "" {
		return nil, err
	}
	list, err := s.loaders.Versions(ctx, srv.Software.Loader)
	if err != nil {
		return nil, fmt.Errorf("upgrades of server %d: %w", id, sourceError(err))
	}
	if i := slices.Index(list, srv.Software.Game); i >= 0 {
		list = list[:i+1]
	}
	return list, nil
}

// storeEdit stores to over from, audited, unless another server holds the
// name or the port it changes. Without a change it does nothing.
func (s *Service) storeEdit(ctx context.Context, by Actor, from, to Server) error {
	what := changes(from, to)
	if len(what) == 0 {
		return nil
	}
	// Only what changes: servers from before M5 may share a port or a
	// directory, and stay editable.
	mine := claim{id: to.ID}
	if to.Name != from.Name {
		mine.name = to.Name
	}
	if to.Port != from.Port {
		mine.port = to.Port
	}
	return inTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := mine.free(ctx, tx); err != nil {
			return err
		}
		if err := update(ctx, tx, to); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, to.ID, "server_edit", strings.Join(what, ", "))
	})
}

// alone runs fn on server id, if by holds at least min on it, while no other
// start, edit, install or deletion of it goes on: what fn reads of it stays true.
func (s *Service) alone(ctx context.Context, by Actor, id int64, min Role, fn func(Server) error) error {
	// First without the lock, so only servers by may touch get one.
	if _, err := s.allowed(ctx, by, id, min); err != nil {
		return err
	}
	defer s.locks.lock(id)()
	srv, err := s.allowed(ctx, by, id, min)
	if err != nil {
		return err
	}
	return fn(srv)
}

// serverLocks is one lock per server, by id.
type serverLocks struct {
	mu    sync.Mutex
	locks map[int64]*sync.Mutex
}

// lock takes server id's lock, and returns what lets it go.
func (l *serverLocks) lock(id int64) (unlock func()) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[int64]*sync.Mutex{}
	}
	one, ok := l.locks[id]
	if !ok {
		one = &sync.Mutex{}
		l.locks[id] = one
	}
	l.mu.Unlock()
	one.Lock()
	return one.Unlock
}
