package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveDir(t *testing.T) {
	root, dir := newServerDir(t)
	_, outside := newServerDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "world", "region"), 0o755); err != nil {
		t.Fatal(err)
	}
	// What a server links to is not the server's.
	if err := os.Symlink(outside, filepath.Join(dir, "world", "link")); err != nil {
		t.Fatal(err)
	}
	neighbour := filepath.Join(root, "test2")
	if err := os.Mkdir(neighbour, 0o755); err != nil {
		t.Fatal(err)
	}

	for range 2 { // removing it again is no error
		if err := RemoveDir(root, dir); err != nil {
			t.Fatalf("RemoveDir: %v", err)
		}
	}

	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory: %v, want it gone", err)
	}
	for _, kept := range []string{neighbour, filepath.Join(outside, "server.jar")} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("%s: %v, want it untouched", kept, err)
		}
	}
}

func TestRemoveDirRefusesWhatIsNotInsideTheRoot(t *testing.T) {
	root, _ := newServerDir(t)
	_, outside := newServerDir(t)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"the root":              root,
		"outside":               outside,
		"out through dot-dot":   filepath.Join(root, "..", filepath.Base(outside)),
		"a relative path":       "test",
		"through a symlink out": filepath.Join(root, "link", "server.jar"),
	} {
		if err := RemoveDir(root, dir); err == nil {
			t.Errorf("RemoveDir(%s) = nil, want an error", name)
		}
	}
	for _, kept := range []string{filepath.Join(root, "test", "server.jar"), filepath.Join(outside, "server.jar")} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("%s: %v, want it untouched", kept, err)
		}
	}
}

func TestProcessRemovesAWorld(t *testing.T) {
	root, dir := newServerDir(t)
	if err := newRunner(root).Remove(t.Context(), fakeSpec(dir)); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory: %v, want it gone", err)
	}
}
