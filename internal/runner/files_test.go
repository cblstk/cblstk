package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

func filePath(t *testing.T, s string) nodeapi.FilePath {
	t.Helper()
	p, err := nodeapi.ParseFilePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProcessWritesAndReadsAFile(t *testing.T) {
	root, dir := newServerDir(t)
	p := newRunner(root)
	req := world.Request{Op: world.OpWrite, Path: filePath(t, "motd.txt")}

	if err := p.File(t.Context(), fakeSpec(dir), req, strings.NewReader("hello"), nil); err != nil {
		t.Fatalf("write: %v", err)
	}

	if got := readFile(t, filepath.Join(dir, "motd.txt")); got != "hello" {
		t.Errorf("the file = %q", got)
	}
	var out bytes.Buffer
	req.Op = world.OpRead
	if err := p.File(t.Context(), fakeSpec(dir), req, nil, func(int64) (io.Writer, error) { return &out, nil }); err != nil || out.String() != "hello" {
		t.Errorf("read = %q, %v", out.String(), err)
	}
}

func TestProcessFileRefuses(t *testing.T) {
	root, dir := newServerDir(t)
	_, outside := newServerDir(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	write := world.Request{Op: world.OpWrite, Path: filePath(t, "x")}
	tests := []struct {
		name string
		ctx  context.Context
		dir  string
		req  world.Request
		want error
	}{
		{name: "a folder outside the root", ctx: t.Context(), dir: outside, req: write, want: ErrInvalidSpec},
		{name: "a missing file", ctx: t.Context(), dir: dir, req: world.Request{Op: world.OpRemove, Path: filePath(t, "nope")}, want: nodeapi.ErrNoFile},
		{name: "once the context has ended", ctx: ended, dir: dir, req: write, want: context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := newRunner(root).File(tt.ctx, fakeSpec(tt.dir), tt.req, strings.NewReader("x"), nil); !errors.Is(err, tt.want) {
				t.Errorf("File: %v, want %v", err, tt.want)
			}
		})
	}
}

// TestProcessFileStopsWithItsContext is an upload whose request ends.
func TestProcessFileStopsWithItsContext(t *testing.T) {
	root, dir := newServerDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	content := readerFunc(func(b []byte) (int, error) { cancel(); return len(b), nil })

	err := newRunner(root).File(ctx, fakeSpec(dir), world.Request{Op: world.OpWrite, Path: filePath(t, "x")}, content, nil)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("File: %v, want context.Canceled", err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
