package runner

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// Worlds is a runner that can pack its servers' worlds into backups, restore
// them and remove them. Packing and restoring stop when ctx ends.
type Worlds interface {
	// Pack writes the world of s to w, as world.Pack does.
	Pack(ctx context.Context, s Spec, w io.Writer) error
	// Restore replaces the world of s with the backup r holds, as
	// world.Restore does. The server must not be running.
	Restore(ctx context.Context, s Spec, r io.Reader) error
	// Remove removes the world of s for good. The server must not be
	// running. A world that is not there is no error, so a removal that
	// failed halfway can be tried again.
	Remove(ctx context.Context, s Spec) error
}

// Files is a runner that does file requests on its servers' worlds.
type Files interface {
	// File does what req asks in the world of s, as world.Do does, until
	// ctx ends. Its errors are world.Do's.
	File(ctx context.Context, s Spec, req world.Request, content io.Reader, open nodeapi.FileSink) error
}

var (
	_ Worlds = (*Process)(nil)
	_ Files  = (*Process)(nil)
)

// Pack writes the world in s.Dir, which must be inside the root, to w.
func (p *Process) Pack(ctx context.Context, s Spec, w io.Writer) error {
	return p.inWorld(ctx, s, func(dir *os.Root) error {
		return world.Pack(dir, ctxWriter{ctx: ctx, w: w}, p.log())
	})
}

// Restore replaces the world in s.Dir, which must be inside the root, with
// the backup r holds. The caller makes sure the server is not running: the
// process runner does not track its servers.
func (p *Process) Restore(ctx context.Context, s Spec, r io.Reader) error {
	return p.inWorld(ctx, s, func(dir *os.Root) error {
		return world.Restore(ctxReader{ctx: ctx, r: r}, dir)
	})
}

// Remove removes s.Dir, which must be inside the root: here a server's
// world is its directory. As in Restore, the caller makes sure the server is
// not running.
func (p *Process) Remove(ctx context.Context, s Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := RemoveDir(p.Root, s.Dir); err != nil {
		return fmt.Errorf("remove world: %w", err)
	}
	return nil
}

// File does what req asks in s.Dir, which must be inside the root.
func (p *Process) File(ctx context.Context, s Spec, req world.Request, content io.Reader, open nodeapi.FileSink) error {
	return p.inWorld(ctx, s, func(dir *os.Root) error {
		return world.Do(dir, req, ctxReader{ctx: ctx, r: content}, open)
	})
}

// inWorld calls f with the world of s, once s.Dir is checked.
func (p *Process) inWorld(ctx context.Context, s Spec, f func(*os.Root) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := p.serverDir(s.Dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("world: %w", err)
	}
	defer func() { _ = root.Close() }()
	return f(root)
}

func (p *Process) log() *slog.Logger { return cmp.Or(p.Log, slog.Default()) }

// ctxWriter writes to w until ctx ends. It lives for one Pack call.
type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (c ctxWriter) Write(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.w.Write(b)
}

// ctxReader reads from r until ctx ends. It lives for one call.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}
