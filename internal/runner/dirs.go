package runner

import (
	"fmt"
	"os"
	"path/filepath"
)

// RelDir returns dir, a server's directory, relative to root, the directory
// they are all in. It refuses one that is not strictly inside root by its
// name; an os.Root on root keeps symlinks from leading out of it.
func RelDir(root, dir string) (string, error) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%w: dir %s is not inside %s", ErrInvalidSpec, dir, root)
	}
	return rel, nil
}

// RemoveDir removes dir, a server's directory inside root, with all it
// holds. One that is not there is no error. It follows no symlink: a dir
// that is one is removed, not what it leads to.
func RemoveDir(root, dir string) error {
	rel, err := RelDir(root, dir)
	if err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return r.RemoveAll(rel)
}
