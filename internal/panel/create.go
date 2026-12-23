package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// ErrEULA means a server was asked for without accepting Minecraft's EULA,
// which the node writes down as accepted.
var ErrEULA = errors.New("the Minecraft EULA must be accepted")

// ErrSource means a loader's metadata could not be read: its site is down,
// or answers something else.
var ErrSource = errors.New("the list of versions can't be read right now")

// ErrUnstable means the loader has no stable build for a Minecraft version,
// and whoever asked did not say that one which isn't will do.
var ErrUnstable = errors.New("there is no stable build yet: accept an unstable one, or pick another version")

// firstPort is Minecraft's own port, and the first FreePort suggests.
const firstPort = 25565

// Loaders is where the panel looks up the software a server can run.
// *loaders.Client implements it.
type Loaders interface {
	Versions(ctx context.Context, l loaders.Loader) ([]string, error)
	Resolve(ctx context.Context, l loaders.Loader, game string) (loaders.Resolved, error)
	Newer(ctx context.Context, from, to loaders.Pinned) (bool, error)
	Java(ctx context.Context, game string) (int, error)
}

// sourceError is err, from a lookup, as an ErrSource unless the answer was
// that there is no such loader or build.
func sourceError(err error) error {
	return lookupError(err, ErrSource, loaders.ErrNoBuild, loaders.ErrUnknownLoader)
}

// lookupError is err, from a lookup elsewhere, as an unreadable unless it is
// one of answers.
func lookupError(err, unreadable error, answers ...error) error {
	if err == nil || slices.ContainsFunc(answers, func(answer error) bool { return errors.Is(err, answer) }) {
		return err
	}
	return fmt.Errorf("%w: %w", unreadable, err)
}

// acceptable refuses a build that is not stable unless that was accepted.
func acceptable(r loaders.Resolved, accepted bool) error {
	if r.Channel != loaders.Stable && !accepted {
		return fmt.Errorf("%w: %s is %s", ErrUnstable, r.Pinned, r.Channel)
	}
	return nil
}

// CreateServer is a server to create, its software downloaded for it.
type CreateServer struct {
	Name       string
	Loader     loaders.Loader
	Game       string // the Minecraft version
	JavaPath   string
	JavaArgs   []string
	Port       int
	MemLimitMB int
	Owner      string // the username of its owner, "" for none
	AcceptEULA bool   // the asking admin accepts Minecraft's EULA
	// AcceptUnstable installs a build that is not stable when there is no
	// other.
	AcceptUnstable bool
}

// Create stores a new, stopped server with a directory of its own, named
// after its id, and has the node install its software there: the loader's
// current build for the version. Admins only. If the node refuses the
// install, the server exists all the same, and is returned with the error.
func (s *Service) Create(ctx context.Context, by Actor, cs CreateServer) (Server, error) {
	srv, d, err := s.newServer(ctx, by, cs)
	if err != nil {
		return Server{}, fmt.Errorf("create server %q: %w", cs.Name, err)
	}
	err = inTx(ctx, s.db, func(tx *sql.Tx) error {
		if srv.ID, err = nextID(ctx, tx); err != nil {
			return err
		}
		srv.Dir = filepath.Join(s.serversDir, strconv.FormatInt(srv.ID, 10))
		if err := insert(ctx, tx, srv); err != nil {
			return err
		}
		if err := auditOn(ctx, tx, by, srv.ID, "server_create", srv.Software.String()); err != nil {
			return err
		}
		if cs.Owner == "" {
			return nil
		}
		return grantRole(ctx, tx, by, srv.ID, cs.Owner, RoleOwner)
	})
	if err != nil {
		return Server{}, fmt.Errorf("create server %q: %w", cs.Name, err)
	}
	if srv, err = s.server(ctx, by, srv.ID); err != nil {
		return Server{}, err
	}
	if err := s.node.InstallServer(ctx, srv.spec(), d); err != nil {
		return srv, fmt.Errorf("server %d is created, but not installed: %w", srv.ID, err)
	}
	return srv, nil
}

// newServer checks that by may create cs and that its values are valid, and
// only then looks up its software. The server it returns has no id and no
// directory yet.
func (s *Service) newServer(ctx context.Context, by Actor, cs CreateServer) (Server, nodeapi.Download, error) {
	if !by.Admin {
		return Server{}, nodeapi.Download{}, ErrForbidden
	}
	if !cs.AcceptEULA {
		return Server{}, nodeapi.Download{}, ErrEULA
	}
	srv := Server{Name: cs.Name, JavaPath: cs.JavaPath, JavaArgs: cs.JavaArgs, Port: cs.Port, MemLimitMB: cs.MemLimitMB}
	if err := invalid(srv.checks()); err != nil {
		return Server{}, nodeapi.Download{}, err
	}
	r, err := s.loaders.Resolve(ctx, cs.Loader, cs.Game)
	if err != nil {
		return Server{}, nodeapi.Download{}, sourceError(err)
	}
	if err := acceptable(r, cs.AcceptUnstable); err != nil {
		return Server{}, nodeapi.Download{}, err
	}
	srv.Software, srv.Jar = r.Pinned, r.Download.File()
	return srv, r.Download, nil
}

// Versions returns the Minecraft versions a server can be created with on
// l, newest first. Admins only.
func (s *Service) Versions(ctx context.Context, by Actor, l loaders.Loader) ([]string, error) {
	if !by.Admin {
		return nil, fmt.Errorf("versions of %s: %w", l, ErrForbidden)
	}
	list, err := s.loaders.Versions(ctx, l)
	return list, sourceError(err)
}

// Java returns the major Java version a Minecraft version needs, or 0 if
// Mojang does not say. Anyone may ask: it is about no server.
func (s *Service) Java(ctx context.Context, game string) (int, error) {
	major, err := s.loaders.Java(ctx, game)
	return major, sourceError(err)
}

// Channel returns how finished the build is that l has for a Minecraft
// version: what Create and Edit want accepted unless it is stable. Anyone may
// ask: it is about no server.
func (s *Service) Channel(ctx context.Context, l loaders.Loader, game string) (loaders.Channel, error) {
	r, err := s.loaders.Resolve(ctx, l, game)
	return r.Channel, sourceError(err)
}

// FreePort returns the lowest port from Minecraft's own that no server has,
// to suggest for a new one. Admins only.
func (s *Service) FreePort(ctx context.Context, by Actor) (int, error) {
	if !by.Admin {
		return 0, fmt.Errorf("free port: %w", ErrForbidden)
	}
	list, err := s.servers(ctx, by)
	if err != nil {
		return 0, fmt.Errorf("free port: %w", err)
	}
	port := firstPort
	for slices.ContainsFunc(list, func(srv Server) bool { return srv.Port == port }) {
		port++
	}
	return port, nil
}
