package world

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func testRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, dir
}

func newPath(t *testing.T, s string) nodeapi.FilePath {
	t.Helper()
	p, err := nodeapi.ParseFilePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWriteLimits(t *testing.T) {
	room := func(free ...uint64) func(*os.Root) (uint64, error) {
		return func(*os.Root) (uint64, error) {
			now := free[0]
			if len(free) > 1 {
				free = free[1:]
			}
			return now, nil
		}
	}
	noAnswer := errors.New("no answer")
	tests := []struct {
		name string
		lim  fileLimits
		want error
	}{
		{name: "just within", lim: fileLimits{bytes: 10, minFree: 5, freeEvery: 4, free: room(5)}},
		{name: "too big", lim: fileLimits{bytes: 9, minFree: 5, freeEvery: 4, free: room(5)}, want: nodeapi.ErrFileTooBig},
		{name: "a full disk", lim: fileLimits{bytes: 10, minFree: 5, freeEvery: 4, free: room(4)}, want: nodeapi.ErrNoSpace},
		{name: "a disk that fills up", lim: fileLimits{bytes: 10, minFree: 5, freeEvery: 4, free: room(5, 4)}, want: nodeapi.ErrNoSpace},
		{name: "a disk that cannot say", lim: fileLimits{bytes: 10, freeEvery: 4, free: func(*os.Root) (uint64, error) { return 0, noAnswer }}, want: noAnswer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, dir := testRoot(t)
			// One byte at a time: the free space is looked at as it goes.
			content := io.MultiReader(strings.NewReader("01234"), strings.NewReader("56789"))

			err := do(root, Request{Op: OpWrite, Path: newPath(t, "f")}, content, nil, tt.lim)

			if !errors.Is(err, tt.want) {
				t.Errorf("write: %v, want %v", err, tt.want)
			}
			got, readErr := os.ReadFile(filepath.Join(dir, "f"))
			if tt.want == nil && string(got) != "0123456789" {
				t.Errorf("file = %q, %v; want it whole", got, readErr)
			}
			if entries, _ := os.ReadDir(dir); tt.want != nil && len(entries) != 0 {
				t.Errorf("a refused write left %v", entries)
			}
		})
	}
}

// TestAWriteLooksAtTheDiskAsItGoes: before it begins, and after every
// freeEvery bytes.
func TestAWriteLooksAtTheDiskAsItGoes(t *testing.T) {
	root, _ := testRoot(t)
	looks := 0
	lim := fileLimits{bytes: 100, freeEvery: 10, free: func(*os.Root) (uint64, error) { looks++; return 1, nil }}
	content := iotest.OneByteReader(strings.NewReader(strings.Repeat("a", 100)))
	if err := do(root, Request{Op: OpWrite, Path: newPath(t, "f")}, content, nil, lim); err != nil {
		t.Fatal(err)
	}
	if looks != 11 {
		t.Errorf("%d looks at the free space, want 11", looks)
	}
}

func TestADiskThatFillsMeanwhile(t *testing.T) {
	if err := diskFull(&os.PathError{Op: "write", Err: syscall.ENOSPC}); !errors.Is(err, nodeapi.ErrNoSpace) {
		t.Errorf("ENOSPC = %v, want ErrNoSpace", err)
	}
	if err := diskFull(io.ErrClosedPipe); errors.Is(err, nodeapi.ErrNoSpace) || !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("another error = %v, want it as it is", err)
	}
}

func TestFreeSpaceOfARealDisk(t *testing.T) {
	root, _ := testRoot(t)
	if free, err := freeSpace(root); err != nil || free == 0 {
		t.Errorf("freeSpace = %d, %v; want some", free, err)
	}
}

func TestListIsCapped(t *testing.T) {
	for _, tt := range []struct {
		entries  int
		wantMore bool
	}{{entries: 3}, {entries: 2, wantMore: true}} {
		root, dir := testRoot(t)
		for _, name := range []string{"c", "a", "b"} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var out strings.Builder

		err := do(root, Request{Op: OpList}, nil, func(int64) (io.Writer, error) { return &out, nil }, fileLimits{entries: tt.entries})

		var l nodeapi.FileList
		if err := errors.Join(err, json.Unmarshal([]byte(out.String()), &l)); err != nil {
			t.Fatal(err)
		}
		if len(l.Entries) != tt.entries || l.More != tt.wantMore || l.Entries[0].Name != "a" {
			t.Errorf("a list of at most %d = %+v", tt.entries, l)
		}
	}
}
