package systemd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

const (
	// templateMarker, in a world directory, records that the template has
	// been copied into it.
	templateMarker = ".cblstk-template-copied"
	// partSuffix marks a file still being copied. It is renamed into place
	// once complete, so a copy cut short never leaves half a file.
	partSuffix = ".cblstk-part"
)

// CopyTemplate brings a server's world directory up to date with its
// template directory, which holds the jar and the starting files.
//
// Until the world holds the marker, every file and directory of the
// template the world lacks is copied, and nothing in the world is
// overwritten; then the marker is written. Running it again after a crash
// finishes the copy. After that, only the jar is copied again, when its size
// or modification time differs from the template's. Symlinks and special
// files in the template are never copied, and nothing is written outside the
// world directory.
func CopyTemplate(template, world, jar string) error {
	if err := runner.CheckJar(template, jar); err != nil {
		return err
	}
	src, err := os.OpenRoot(template)
	if err != nil {
		return fmt.Errorf("template: %w", err)
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenRoot(world)
	if err != nil {
		return fmt.Errorf("world: %w", err)
	}
	defer func() { _ = dst.Close() }()
	c := copier{src: src, dst: dst}
	if err := c.copyOnce(); err != nil {
		return fmt.Errorf("copy template: %w", err)
	}
	if err := c.updateJar(jar); err != nil {
		return fmt.Errorf("copy jar: %w", err)
	}
	return nil
}

// copier copies from a template into a world, each confined to its own
// directory.
type copier struct{ src, dst *os.Root }

// copyOnce copies the template into the world unless the marker says it has
// been done.
func (c copier) copyOnce() error {
	_, err := c.dst.Lstat(templateMarker)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := fs.WalkDir(c.src.FS(), ".", c.copyMissing); err != nil {
		return err
	}
	return c.dst.WriteFile(templateMarker, nil, 0o644)
}

// copyMissing copies one template entry the world lacks; fs.WalkDir calls
// it for every entry. A template directory where the world has a file is
// skipped with everything in it.
func (c copier) copyMissing(name string, d fs.DirEntry, err error) error {
	if err != nil || name == "." {
		return err
	}
	if missing, err := c.missing(name, d); err != nil || !missing {
		return err
	}
	return c.create(name, d)
}

// missing reports whether the world lacks name. Where the world has a file
// and the template a directory, the directory is skipped: the world's own
// file wins.
func (c copier) missing(name string, d fs.DirEntry) (bool, error) {
	have, err := c.dst.Lstat(name)
	switch {
	case err == nil && d.IsDir() && !have.IsDir():
		return false, fs.SkipDir
	case err == nil:
		return false, nil
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	}
	return false, err
}

// create copies the template entry name, which the world lacks.
func (c copier) create(name string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	switch {
	case d.IsDir():
		return c.mkdir(name, info.Mode().Perm())
	case d.Type().IsRegular():
		return c.copyFile(name, info)
	default: // symlinks, FIFOs, devices and sockets are never copied
		return nil
	}
}

// updateJar copies the template's jar into the world unless the world's
// has the same size and modification time.
func (c copier) updateJar(jar string) error {
	want, err := c.src.Lstat(jar)
	if err != nil {
		return err
	}
	have, err := c.dst.Lstat(jar)
	if err == nil && have.Mode().IsRegular() && have.Size() == want.Size() && have.ModTime().Equal(want.ModTime()) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return c.copyFile(jar, want)
}

// mkdir makes a world directory with exactly perm, whatever the umask.
func (c copier) mkdir(name string, perm fs.FileMode) error {
	if err := c.dst.Mkdir(name, perm); err != nil {
		return err
	}
	return c.dst.Chmod(name, perm)
}

// copyFile copies the template file name, described by info, into the
// world with its permissions and modification time. It writes a part file
// first and renames it over name, which replaces whatever name was, a
// symlink included, without following it.
func (c copier) copyFile(name string, info fs.FileInfo) error {
	part := name + partSuffix
	if err := c.dst.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := c.writePart(name, part, info.Mode().Perm()); err != nil {
		return err
	}
	if err := c.dst.Chtimes(part, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return c.dst.Rename(part, name)
}

// writePart copies the content of the template file name into the new world
// file part, with exactly perm.
func (c copier) writePart(name, part string, perm fs.FileMode) error {
	in, err := c.src.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := c.dst.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return c.dst.Chmod(part, perm)
}
