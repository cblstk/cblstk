package systemd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

var (
	_ runner.Worlds = (*Runner)(nil)
	_ runner.Files  = (*Runner)(nil)
)

// Pack has server s's files unit pack its world, and copies the backup to
// w. It returns once the unit has ended, with an error unless the unit
// exited 0: a backup cut short is never taken for a whole one. It works
// while the server runs too; the files unit shares its user and world.
func (r *Runner) Pack(ctx context.Context, s runner.Spec, w io.Writer) error {
	return r.withFiles(ctx, s.ID, func(conn *net.UnixConn) error { return packFiles(conn, w) })
}

// Restore has server s's files unit replace its world with the backup
// backup holds. The server's unit must be inactive or failed: a world is
// never restored under a running server.
func (r *Runner) Restore(ctx context.Context, s runner.Spec, backup io.Reader) error {
	if s.ID >= 1 {
		if err := r.checkStopped(ctx, UnitName(s.ID)); err != nil {
			return fmt.Errorf("restore server %d: %w", s.ID, err)
		}
	}
	return r.withFiles(ctx, s.ID, func(conn *net.UnixConn) error { return restoreFiles(conn, backup) })
}

// File has server s's files unit do what req asks in its world. What the
// unit refuses is no failure of the unit.
func (r *Runner) File(ctx context.Context, s runner.Spec, req world.Request, content io.Reader, open nodeapi.FileSink) error {
	var refusal error
	err := r.withFiles(ctx, s.ID, func(conn *net.UnixConn) (err error) {
		refusal, err = requestFile(conn, req, content, open)
		return err
	})
	if err != nil {
		return err
	}
	return refusal
}

// Remove has systemd remove the StateDirectory of server s's units, its
// world; s.Dir, the template, stays. Neither unit may be running. Nothing
// here touches a path itself: the world is the server's user's.
func (r *Runner) Remove(ctx context.Context, s runner.Spec) error {
	if s.ID < 1 {
		return fmt.Errorf("remove world: %w: server ID %d", runner.ErrInvalidSpec, s.ID)
	}
	for _, unit := range []string{UnitName(s.ID), FilesUnitName(s.ID)} {
		if err := r.checkStopped(ctx, unit); err != nil {
			return fmt.Errorf("remove world of server %d: %w", s.ID, err)
		}
		// systemctl clean refuses a failed unit, and systemd remembers one
		// for ever. A unit that never failed has nothing to reset.
		if _, err := r.systemctl(ctx, "reset-failed", unit); err != nil {
			r.log().Debug("reset-failed", "unit", unit, "err", err)
		}
	}
	if _, err := r.systemctl(ctx, "clean", "--what=state", UnitName(s.ID)); err != nil {
		return fmt.Errorf("remove world of server %d: %w", s.ID, err)
	}
	return nil
}

// checkStopped makes sure unit is inactive or failed.
func (r *Runner) checkStopped(ctx context.Context, unit string) error {
	props, err := r.show(ctx, unit, []string{"ActiveState"})
	if err != nil {
		return err
	}
	if state := props["ActiveState"]; state != "inactive" && state != "failed" {
		return fmt.Errorf("%s is %s: stop it first", unit, state)
	}
	return nil
}

// withFiles starts server id's files unit, has serve use its files.sock,
// and waits for the unit to end.
func (r *Runner) withFiles(ctx context.Context, id int64, serve func(*net.UnixConn) error) error {
	if id < 1 {
		return fmt.Errorf("%w: server ID %d", runner.ErrInvalidSpec, id)
	}
	if err := r.runFiles(ctx, FilesUnitName(id), id, serve); err != nil {
		return fmt.Errorf("files of server %d: %w", id, err)
	}
	return nil
}

// runFiles runs the files unit for one request. Once the unit has
// started, anything that goes wrong on the node's side stops it, so it
// never waits for a node that left.
func (r *Runner) runFiles(ctx context.Context, unit string, id int64, serve func(*net.UnixConn) error) error {
	// A unit that never failed has nothing to reset, which is no reason
	// not to start it.
	_, err := r.systemctl(ctx, "reset-failed", unit)
	r.log().Debug("reset-failed", "unit", unit, "err", err)
	// Type=notify: start returns once files.sock listens.
	if _, err := r.systemctl(ctx, "start", unit); err != nil {
		return err
	}
	conn, err := r.dialFiles(ctx, unit, id)
	if err != nil {
		r.stopUnit(unit)
		return err
	}
	serveErr := serveConn(ctx, conn, serve)
	if serveErr != nil {
		r.stopUnit(unit)
	}
	code, err := r.waitForEnd(ctx, unit)
	switch {
	case err != nil:
		return errors.Join(serveErr, err)
	case code != 0:
		return errors.Join(serveErr, fmt.Errorf("%s exited with status %d: its journal says why", unit, code))
	}
	return serveErr
}

// dialFiles connects to the files unit's socket, and makes sure the unit's
// own helper serves it: the socket's directory belongs to the server's
// user.
func (r *Runner) dialFiles(ctx context.Context, unit string, id int64) (*net.UnixConn, error) {
	path := filepath.Join(r.Runtime, filesRuntime, strconv.FormatInt(id, 10), FilesName)
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := r.checkPeer(ctx, unit, conn, "active"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// serveConn has serve use conn, which it closes when ctx ends.
func serveConn(ctx context.Context, conn *net.UnixConn, serve func(*net.UnixConn) error) error {
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	err := serve(conn) // before ctx.Err(): serving is what may outlast ctx
	return errors.Join(ctx.Err(), err)
}
