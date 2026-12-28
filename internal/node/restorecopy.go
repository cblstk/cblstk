package node

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// RestoreCopy replaces s's world with the backup that content has, and returns
// once that has ended. A restore empties the world before it unpacks, so all of
// content is stored first, within the limits of a backup, and checked: a copy
// that is damaged, or stops halfway, leaves the world as it was.
func (n *Local) RestoreCopy(ctx context.Context, s nodeapi.Server, content io.Reader) error {
	if err := n.restoreCopy(ctx, s, content); err != nil {
		return fmt.Errorf("restore server %d from a copy: %w", s.ID, err)
	}
	return nil
}

func (n *Local) restoreCopy(ctx context.Context, s nodeapi.Server, content io.Reader) error {
	worlds, err := n.worlds()
	if err != nil {
		return err
	}
	srv, err := n.beginRestore(s.ID)
	if err != nil {
		return err
	}
	defer n.tasks.Done()
	storing, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(n.background, cancel)()
	part := filepath.Join(n.backupDir(s.ID), "copy"+backupSuffix+partSuffix)
	err = n.withPart(s.ID, part, func(w io.Writer) error {
		return world.Check(io.TeeReader(cutShort{storing, content}, w))
	}, func(part string) error { return n.restoreFile(worlds, runnerSpec(s), part) })
	n.endTask(srv, nodeapi.TaskRestore, nodeapi.BackupName{}, err)
	return err
}

// beginRestore gives server id a restore task. The caller calls endTask, and
// n.tasks.Done once it has ended.
func (n *Local) beginRestore(id int64) (*server, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.idleServer(id)
	if err != nil {
		return nil, err
	}
	srv.task = nodeapi.TaskRestore
	n.tasks.Add(1)
	return srv, nil
}

// cutShort reads r until ctx ends.
type cutShort struct {
	ctx context.Context
	r   io.Reader
}

func (c cutShort) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
