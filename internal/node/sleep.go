package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// listenFunc binds a sleeping server's port.
type listenFunc func(port int) (net.Listener, error)

// listenTCP binds port on every address, as a server does by default.
func listenTCP(port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(port)))
}

// emptySince is since when a server has had nobody on, after its sample
// at now: since, or now if it was not empty before. It is zero while the
// server is not running, someone plays, or the count is unknown: a server
// is never put to sleep on a guess.
func emptySince(since time.Time, state nodeapi.State, p nodeapi.Players, now time.Time) time.Time {
	switch {
	case state != nodeapi.StateRunning || !p.Known || p.Online > 0:
		return time.Time{}
	case since.IsZero():
		return now
	}
	return since
}

// sleepDue reports whether a server empty since since sleeps at now, when
// it sleeps after after; 0 is never.
func sleepDue(since time.Time, after time.Duration, now time.Time) bool {
	return after > 0 && !since.IsZero() && now.Sub(since) >= after
}

// UpdateServer keeps s as the spec of a server the node knows: the next
// sample pings its port and goes by its SleepAfter, and a wake starts it
// with s. A sleeping server keeps listening on the port it slept on. A
// server the node does not know is left unknown.
func (n *Local) UpdateServer(_ context.Context, s nodeapi.Server) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if srv := n.servers[s.ID]; srv != nil {
		srv.spec = s
	}
	return nil
}

// SleepServer puts s to sleep. A starting or running server is stopped
// and sleeps once it has exited; a stopping one sleeps once it has
// exited; a stopped one sleeps at once. A crashed one does not, and nor
// does one with a task. While s sleeps the node listens on its port: a
// status ping gets a "sleeping" answer, and a player who joins starts it.
func (n *Local) SleepServer(_ context.Context, s nodeapi.Server) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.sleepServer(s); err != nil {
		return fmt.Errorf("sleep server %d: %w", s.ID, err)
	}
	return nil
}

// sleepServer is SleepServer, with n.mu held.
func (n *Local) sleepServer(s nodeapi.Server) error {
	if n.closed {
		return ErrClosed
	}
	srv := n.server(s.ID)
	srv.spec = s
	switch {
	case srv.state == nodeapi.StateSleeping:
		return nil
	case srv.state == nodeapi.StateStopping:
		srv.sleepAfterExit = true
		return nil
	case srv.task != nodeapi.TaskNone:
		return nodeapi.ErrBusy
	case srv.state.Active():
		n.stopToSleep(srv)
		return nil
	}
	if err := n.sleep(srv); err != nil {
		return err
	}
	n.servers[s.ID] = srv
	return nil
}

// stopToSleep stops srv's process, to sleep once it has exited. srv is
// starting or running, and n.mu is held.
func (n *Local) stopToSleep(srv *server) {
	n.fire(srv, nodeapi.EventStop, 0)
	srv.sleepAfterExit = true
	stopInBackground(srv.inst)
}

// sleepAfterStop puts srv to sleep once the stop that was to end in sleep
// has. One that cannot hold its port stays stopped. A node shutting down
// holds no more ports. n.mu must be held.
func (n *Local) sleepAfterStop(srv *server) {
	if n.closed {
		return
	}
	if err := n.sleep(srv); err != nil {
		n.cfg.log.Warn("server could not sleep: it stays stopped", "server", srv.id, "err", err)
	}
}

// sleep puts stopped srv to sleep, holding its port. n.mu must be held.
func (n *Local) sleep(srv *server) error {
	if _, err := nodeapi.Transition(srv.state, nodeapi.EventSleep); err != nil {
		return err
	}
	if err := n.holdPort(srv); err != nil {
		return err
	}
	n.fire(srv, nodeapi.EventSleep, 0)
	return nil
}

// holdPort listens on srv's port, where a Sleeper answers until letGo.
// n.mu must be held.
func (n *Local) holdPort(srv *server) error {
	if srv.spec.Port <= 0 {
		return errors.New("no port to sleep on")
	}
	ln, err := n.cfg.listen(srv.spec.Port)
	if err != nil {
		return fmt.Errorf("hold port %d: %w", srv.spec.Port, err)
	}
	srv.sleeper = ln
	sl := &mcproto.Sleeper{Wake: func() error { return n.wake(srv) }, Log: n.cfg.log}
	n.supervisors.Go(func() { n.serveAsleep(srv, sl, ln) })
	return nil
}

// serveAsleep runs sl on ln until ln is let go. If ln fails first, srv
// is stopped: nobody could wake it.
func (n *Local) serveAsleep(srv *server, sl *mcproto.Sleeper, ln net.Listener) {
	err := sl.Serve(ln)
	if err == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if srv.sleeper != ln {
		return
	}
	n.cfg.log.Warn("the port of a sleeping server failed: it is stopped", "server", srv.id, "err", err)
	n.letGo(srv)
	n.fire(srv, nodeapi.EventStop, 0)
}

// wake starts sleeping srv with its spec, for a player who joins. A
// server stopped since the player connected stays stopped.
func (n *Local) wake(srv *server) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if srv.state != nodeapi.StateSleeping {
		return errors.New("the server no longer sleeps")
	}
	return n.start(n.background, srv.spec)
}

// backToSleep holds srv's port again after its wake failed, if it is
// sleeping. One that cannot is stopped. n.mu must be held.
func (n *Local) backToSleep(srv *server) {
	if srv.state != nodeapi.StateSleeping {
		return
	}
	if err := n.holdPort(srv); err != nil {
		n.cfg.log.Warn("a sleeping server could not hold its port again: it is stopped", "server", srv.id, "err", err)
		n.fire(srv, nodeapi.EventStop, 0)
	}
}

// letGo closes srv's port, if it holds it. n.mu must be held.
func (n *Local) letGo(srv *server) {
	if srv.sleeper != nil {
		_ = srv.sleeper.Close()
		srv.sleeper = nil
	}
}
