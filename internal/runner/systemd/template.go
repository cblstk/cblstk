package systemd

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// need is what a world asks of its template when its server starts.
type need int

const (
	// needAll: the world has no marker yet, so every template entry it
	// lacks, and the jar.
	needAll need = iota + 1
	// needJar: the template was copied before; only the jar, which is
	// written again when its size or modification time changed.
	needJar
)

// worldNeed reads what the world dst needs from its marker.
func worldNeed(dst *os.Root) (need, error) {
	_, err := dst.Lstat(world.TemplateMarker)
	switch {
	case err == nil:
		return needJar, nil
	case errors.Is(err, fs.ErrNotExist):
		return needAll, nil
	}
	return 0, fmt.Errorf("world: %w", err)
}

// packTemplate writes template as a tar stream for a world that needs n:
// its directories and regular files, or only the jar. Symlinks, special
// files and reserved names are left out, and no link is ever followed.
func packTemplate(w io.Writer, template, jar string, n need) error {
	if err := runner.CheckJar(template, jar); err != nil {
		return err
	}
	src, err := os.OpenRoot(template)
	if err != nil {
		return fmt.Errorf("template: %w", err)
	}
	defer func() { _ = src.Close() }()
	p := packer{src: src, tw: tar.NewWriter(w)}
	if n == needJar {
		err = p.addJar(jar)
	} else {
		err = fs.WalkDir(src.FS(), ".", p.walk)
	}
	if err != nil {
		return fmt.Errorf("pack template: %w", err)
	}
	return p.tw.Close()
}

// packer writes one template's entries to a tar stream.
type packer struct {
	src *os.Root
	tw  *tar.Writer
}

func (p packer) addJar(jar string) error {
	info, err := p.src.Lstat(jar)
	if err != nil {
		return err
	}
	_, err = world.Add(p.tw, p.src, jar, info)
	return err
}

// walk adds one template entry; fs.WalkDir calls it for every entry.
func (p packer) walk(name string, d fs.DirEntry, err error) error {
	switch {
	case err != nil || name == ".":
		return err
	case world.Reserved(name) && d.IsDir():
		return fs.SkipDir
	case world.Reserved(name):
		return nil
	}
	info, err := d.Info()
	if err != nil {
		return err
	}
	_, err = world.Add(p.tw, p.src, name, info)
	return err
}

// unpackTemplate writes the template stream r into the world dst, which
// needs n: it brings a server's world directory up to date with its
// template directory, which holds the jar and the starting files.
//
// Until the world holds the marker, every file and directory of the
// template the world lacks is written, and nothing in the world is
// overwritten; then the marker is written. Unpacking again after a crash
// finishes the copy. After that, only the jar is written again, when its
// size or modification time differs from the template's. It accepts
// directories and regular files only, with names inside the world that
// are not reserved, and exactly one jar; for needJar, nothing but the jar.
// Nothing is written outside the world directory.
func unpackTemplate(r io.Reader, dst *os.Root, jar string, n need) error {
	u := unpacker{dst: dst, jar: jar, need: n, skipped: map[string]bool{}}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("template: %w", err)
		}
		if err := u.entry(hdr, tr); err != nil {
			return fmt.Errorf("template entry %q: %w", hdr.Name, err)
		}
	}
	if !u.gotJar {
		return fmt.Errorf("template: no jar %s", jar)
	}
	if n == needJar {
		return nil
	}
	return world.MarkTemplateCopied(dst)
}

// unpacker writes a template stream into a world, confined to it.
type unpacker struct {
	dst     *os.Root
	jar     string
	need    need
	gotJar  bool
	skipped map[string]bool // template directories where the world has a file
}

// entry writes one template entry, whose content r holds.
func (u *unpacker) entry(hdr *tar.Header, r io.Reader) error {
	name, err := world.EntryName(hdr)
	if err != nil {
		return err
	}
	if name == u.jar && hdr.Typeflag == tar.TypeReg {
		return u.updateJar(hdr, r)
	}
	if u.need == needJar {
		return errors.New("only the jar was asked for")
	}
	return u.copyMissing(name, hdr, r)
}

// copyMissing writes the template entry name, whose content r holds, if the
// world lacks it and it is not inside a skipped directory. Where the world
// has a file and the template a directory, the directory is skipped: the
// world's own file wins.
func (u *unpacker) copyMissing(name string, hdr *tar.Header, r io.Reader) error {
	if u.underSkipped(name) {
		return nil
	}
	isDir := hdr.Typeflag == tar.TypeDir
	have, err := u.dst.Lstat(name)
	switch {
	case err == nil && isDir && !have.IsDir():
		u.skipped[name] = true
		return nil
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	perm := fs.FileMode(hdr.Mode).Perm()
	if isDir {
		return world.Mkdir(u.dst, name, perm)
	}
	return world.CopyFile(u.dst, name, perm, hdr.ModTime, r)
}

// underSkipped reports whether name is inside a skipped directory.
func (u *unpacker) underSkipped(name string) bool {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if u.skipped[dir] {
			return true
		}
	}
	return false
}

// updateJar writes the jar r holds unless the world's has the same size
// and modification time. A second jar is refused.
func (u *unpacker) updateJar(hdr *tar.Header, r io.Reader) error {
	if u.gotJar {
		return errors.New("a second jar")
	}
	u.gotJar = true
	have, err := u.dst.Lstat(u.jar)
	if err == nil && have.Mode().IsRegular() && have.Size() == hdr.Size && have.ModTime().Equal(hdr.ModTime) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return world.CopyFile(u.dst, u.jar, fs.FileMode(hdr.Mode).Perm(), hdr.ModTime, r)
}
