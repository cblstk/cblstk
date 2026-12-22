package node

import (
	"context"
	"fmt"
	"os"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// DeleteServer removes everything the node has of s, and returns once it is
// gone: the world, s's directory, inside the servers directory, and its
// backups. Then the node forgets it. A sleeping server stops first, and lets
// its port go. Meanwhile it has a task, so nothing else touches it. After an
// error the server is still known, and deleting it again removes the rest.
func (n *Local) DeleteServer(ctx context.Context, s nodeapi.Server) error {
	if err := n.deleteServer(ctx, s); err != nil {
		return fmt.Errorf("delete server %d: %w", s.ID, err)
	}
	return nil
}

func (n *Local) deleteServer(ctx context.Context, s nodeapi.Server) error {
	worlds, err := n.worlds()
	if err != nil {
		return err
	}
	// Before anything goes: a server the node can't delete stays whole.
	if _, err := runner.RelDir(n.cfg.servers, s.Dir); err != nil {
		return err
	}
	srv, err := n.beginDelete(s.ID)
	if err != nil {
		return err
	}
	defer n.tasks.Done()
	err = n.removeFiles(ctx, worlds, s)
	n.mu.Lock()
	defer n.mu.Unlock()
	srv.task = nodeapi.TaskNone
	if err != nil {
		return err
	}
	delete(n.servers, s.ID)
	return nil
}

// beginDelete gives server id its delete task. The caller calls
// n.tasks.Done once it has ended.
func (n *Local) beginDelete(id int64) (*server, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.idleServer(id)
	if err != nil {
		return nil, err
	}
	if srv.state == nodeapi.StateSleeping {
		n.letGo(srv)
		n.fire(srv, nodeapi.EventStop, 0)
	}
	srv.task = nodeapi.TaskDelete
	n.tasks.Add(1)
	return srv, nil
}

// removeFiles removes s's world, then its directory, which under systemd is
// only the template, then its backups: they go last, while they are all that
// is left of the world.
func (n *Local) removeFiles(ctx context.Context, worlds runner.Worlds, s nodeapi.Server) error {
	if err := worlds.Remove(ctx, runnerSpec(s)); err != nil {
		return err
	}
	if err := runner.RemoveDir(n.cfg.servers, s.Dir); err != nil {
		return fmt.Errorf("directory: %w", err)
	}
	if err := os.RemoveAll(n.backupDir(s.ID)); err != nil {
		return fmt.Errorf("backups: %w", err)
	}
	return nil
}
