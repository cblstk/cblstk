package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// filesWait is how long a file request waits for the one before it.
const filesWait = 5 * time.Second

// fileUse is a file request a server serves.
type fileUse struct {
	change bool          // it changes the files, so the server doesn't start
	done   chan struct{} // closes when it is over
}

// ListFiles returns what is in the folder dir of s.
func (n *Local) ListFiles(ctx context.Context, s nodeapi.Server, dir nodeapi.FilePath) (nodeapi.FileList, error) {
	return fileAnswer[nodeapi.FileList](ctx, n, s, world.Request{Op: world.OpList, Path: dir})
}

// SumFiles returns the regular files in the folder dir of s, and what each
// hashes to.
func (n *Local) SumFiles(ctx context.Context, s nodeapi.Server, dir nodeapi.FilePath) ([]nodeapi.FileSum, error) {
	return fileAnswer[[]nodeapi.FileSum](ctx, n, s, world.Request{Op: world.OpSums, Path: dir})
}

// fileAnswer does req, which is answered in JSON, on s's files.
func fileAnswer[T any](ctx context.Context, n *Local, s nodeapi.Server, req world.Request) (T, error) {
	var none, answer T
	var out bytes.Buffer
	if err := n.file(ctx, s, req, nil, func(int64) (io.Writer, error) { return &out, nil }); err != nil {
		return none, err
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		return none, fmt.Errorf("%s files of server %d: %w", req.Op, s.ID, err)
	}
	return answer, nil
}

// ReadFile writes the file p of s to what open returns for its size.
func (n *Local) ReadFile(ctx context.Context, s nodeapi.Server, p nodeapi.FilePath, open nodeapi.FileSink) error {
	return n.file(ctx, s, world.Request{Op: world.OpRead, Path: p}, nil, open)
}

// WriteFile writes content to the file p of s, if rule lets it.
func (n *Local) WriteFile(ctx context.Context, s nodeapi.Server, p nodeapi.FilePath, rule nodeapi.WriteRule, content io.Reader) error {
	return n.file(ctx, s, world.Request{Op: world.OpWrite, Path: p, Rule: rule}, content, nil)
}

// MakeDir makes the folder p in s.
func (n *Local) MakeDir(ctx context.Context, s nodeapi.Server, p nodeapi.FilePath) error {
	return n.file(ctx, s, world.Request{Op: world.OpMakeDir, Path: p}, nil, nil)
}

// MoveFile moves from in s to to, which must be free.
func (n *Local) MoveFile(ctx context.Context, s nodeapi.Server, from, to nodeapi.FilePath) error {
	return n.file(ctx, s, world.Request{Op: world.OpMove, Path: from, To: to}, nil, nil)
}

// RemoveFile removes p from s, with all a folder holds.
func (n *Local) RemoveFile(ctx context.Context, s nodeapi.Server, p nodeapi.FilePath) error {
	return n.file(ctx, s, world.Request{Op: world.OpRemove, Path: p}, nil, nil)
}

// file has the runner do req on s's files once it is s's turn, until ctx
// ends or the node shuts down.
func (n *Local) file(ctx context.Context, s nodeapi.Server, req world.Request, content io.Reader, open nodeapi.FileSink) error {
	err := n.doFile(ctx, s, req, content, open)
	if err != nil {
		return fmt.Errorf("%s files of server %d: %w", req.Op, s.ID, err)
	}
	return nil
}

func (n *Local) doFile(ctx context.Context, s nodeapi.Server, req world.Request, content io.Reader, open nodeapi.FileSink) error {
	r, ok := n.runner.(runner.Files)
	if !ok {
		return fmt.Errorf("this runner has no files: %w", errors.ErrUnsupported)
	}
	running, end, err := n.beginFile(ctx, s.ID, !req.Reads())
	if err != nil {
		return err
	}
	defer end()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(n.background, cancel)()
	req.Running = running
	return r.File(ctx, runnerSpec(s), req, content, open)
}

// beginFile waits, at most filesWait, until server id serves no other file
// request, and makes this one its own until end is called. running says the
// server runs.
func (n *Local) beginFile(ctx context.Context, id int64, change bool) (running bool, end func(), err error) {
	timeout := time.NewTimer(filesWait)
	defer timeout.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return false, nil, err
		}
		running, end, before, err := n.tryFile(id, change)
		if before == nil {
			return running, end, err
		}
		select {
		case <-before:
		case <-timeout.C:
			return false, nil, nodeapi.ErrBusy
		case <-ctx.Done():
		}
	}
}

// tryFile is beginFile without the wait: before is what to wait for, if
// another request goes first.
func (n *Local) tryFile(id int64, change bool) (running bool, end func(), before <-chan struct{}, err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	srv := n.server(id)
	switch {
	case n.closed:
		return false, nil, nil, ErrClosed
	case n.files[id] != nil:
		return false, nil, n.files[id].done, nil
	case srv.task != nodeapi.TaskNone, change && !srv.state.CanBackUp():
		return false, nil, nil, nodeapi.ErrBusy
	}
	use := &fileUse{change: change, done: make(chan struct{})}
	n.files[id] = use
	n.tasks.Add(1)
	return srv.state == nodeapi.StateRunning, func() { n.endFile(id, use) }, nil, nil
}

func (n *Local) endFile(id int64, use *fileUse) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.files, id)
	close(use.done)
	n.tasks.Done()
}
