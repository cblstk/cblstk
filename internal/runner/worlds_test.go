package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestProcessPacksAndRestoresAWorld(t *testing.T) {
	root, dir := newServerDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "world"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "world", "level.dat"), []byte("backed up"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newRunner(root)
	var backup bytes.Buffer
	if err := p.Pack(t.Context(), fakeSpec(dir), &backup); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "world", "level.dat"), []byte("played since"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "added-since.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := p.Restore(t.Context(), fakeSpec(dir), &backup); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if got := readFile(t, filepath.Join(dir, "world", "level.dat")); got != "backed up" {
		t.Errorf("level.dat = %q, want the backed up one", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "added-since.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file added since the backup: %v, want it gone", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "server.jar")); err != nil {
		t.Errorf("the jar: %v, want it restored", err)
	}
}

func TestProcessWorldsRefuseADirOutsideTheRoot(t *testing.T) {
	root, _ := newServerDir(t)
	_, outside := newServerDir(t)
	p := newRunner(root)

	err := p.Pack(t.Context(), fakeSpec(outside), io.Discard)
	if !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("Pack: %v, want ErrInvalidSpec", err)
	}
	err = p.Restore(t.Context(), fakeSpec(outside), strings.NewReader("anything"))
	if !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("Restore: %v, want ErrInvalidSpec", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "server.jar")); err != nil {
		t.Errorf("the jar outside the root: %v, want it untouched", err)
	}
}

func TestProcessWorldsStopWhenTheContextEnds(t *testing.T) {
	root, dir := newServerDir(t)
	p := newRunner(root)
	var backup bytes.Buffer
	if err := p.Pack(t.Context(), fakeSpec(dir), &backup); err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()

	if err := p.Pack(ended, fakeSpec(dir), io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("Pack: %v, want context.Canceled", err)
	}
	if err := p.Restore(ended, fakeSpec(dir), bytes.NewReader(backup.Bytes())); !errors.Is(err, context.Canceled) {
		t.Errorf("Restore: %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "server.jar")); err != nil {
		t.Errorf("the jar: %v, want the world untouched", err)
	}
}

// cancelOnWrite ends a context on its first write, as a node shutting
// down while a backup is written would.
type cancelOnWrite struct {
	cancel context.CancelFunc
	n      int
}

func (c *cancelOnWrite) Write(b []byte) (int, error) {
	c.cancel()
	c.n += len(b)
	return len(b), nil
}

func TestProcessPackStopsWhenTheContextEndsHalfway(t *testing.T) {
	root, dir := newServerDir(t)
	// Random bytes gzip cannot shrink, so the pack writes often.
	big := make([]byte, 1<<20)
	_, _ = rand.NewChaCha8([32]byte{}).Read(big)
	if err := os.WriteFile(filepath.Join(dir, "region.mca"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	w := &cancelOnWrite{cancel: cancel}

	err := newRunner(root).Pack(ctx, fakeSpec(dir), w)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("Pack: %v, want context.Canceled", err)
	}
	if w.n >= len(big) {
		t.Errorf("%d bytes written after the context ended, want the pack stopped", w.n)
	}
}

func TestProcessRestoreStopsWhenTheContextEndsHalfway(t *testing.T) {
	root, dir := newServerDir(t)
	if err := os.WriteFile(filepath.Join(dir, "region.mca"), bytes.Repeat([]byte("r"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newRunner(root)
	var backup bytes.Buffer
	if err := p.Pack(t.Context(), fakeSpec(dir), &backup); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	// The first read ends the context: every read after it is refused.
	r := io.TeeReader(io.LimitReader(&backup, 512), writerFunc(func(b []byte) (int, error) { cancel(); return len(b), nil }))

	err := p.Restore(ctx, fakeSpec(dir), io.MultiReader(r, &backup))

	if !errors.Is(err, context.Canceled) {
		t.Errorf("Restore: %v, want context.Canceled", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, world.TemplateMarker)); err == nil {
		t.Error("a restore cut short left the marker")
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func TestCtxWriterStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var b bytes.Buffer
	w := ctxWriter{ctx: ctx, w: &b}
	if n, err := w.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatalf("Write = %d, %v; want 3, nil", n, err)
	}
	cancel()
	if n, err := w.Write([]byte("def")); n != 0 || !errors.Is(err, context.Canceled) || b.String() != "abc" {
		t.Errorf("Write after the context ended = %d, %v, wrote %q; want 0, context.Canceled, nothing", n, err, b.String())
	}
}
