package systemd

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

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

// worldNeed reads what world needs from its marker.
func worldNeed(world *os.Root) (need, error) {
	_, err := world.Lstat(templateMarker)
	switch {
	case err == nil:
		return needJar, nil
	case errors.Is(err, fs.ErrNotExist):
		return needAll, nil
	}
	return 0, fmt.Errorf("world: %w", err)
}

// reserved reports whether a template entry's base name is one the copy
// itself uses: the marker and part files are never sent or received.
func reserved(name string) bool {
	base := path.Base(name)
	return base == templateMarker || strings.HasSuffix(base, partSuffix)
}

// CopyTemplate brings a server's world directory up to date with its
// template directory, which holds the jar and the starting files: the
// template is packed as the node sends it and unpacked as the supervisor
// receives it.
//
// Until the world holds the marker, every file and directory of the
// template the world lacks is copied, and nothing in the world is
// overwritten; then the marker is written. Running it again after a crash
// finishes the copy. After that, only the jar is copied again, when its size
// or modification time differs from the template's. Symlinks and special
// files in the template are never copied, and nothing is written outside the
// world directory.
func CopyTemplate(template, world, jar string) error {
	dst, err := os.OpenRoot(world)
	if err != nil {
		return fmt.Errorf("world: %w", err)
	}
	defer func() { _ = dst.Close() }()
	n, err := worldNeed(dst)
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := packTemplate(pw, template, jar, n)
		_ = pw.CloseWithError(err)
		packed <- err
	}()
	unpackErr := unpackTemplate(pr, dst, jar, n)
	_ = pr.CloseWithError(errUnpacked)
	if err := <-packed; err != nil && !errors.Is(err, errUnpacked) {
		return err
	}
	return unpackErr
}

// errUnpacked tells a packer its reader has stopped reading.
var errUnpacked = errors.New("the world stopped reading the template")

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
	return p.add(jar, info)
}

// walk adds one template entry; fs.WalkDir calls it for every entry.
func (p packer) walk(name string, d fs.DirEntry, err error) error {
	switch {
	case err != nil || name == ".":
		return err
	case reserved(name) && d.IsDir():
		return fs.SkipDir
	case reserved(name):
		return nil
	}
	info, err := d.Info()
	if err != nil {
		return err
	}
	return p.add(name, info)
}

// add writes the entry name, described by info, if it is a directory or a
// regular file. Only its permission bits go with it; the owner never does.
func (p packer) add(name string, info fs.FileInfo) error {
	hdr := &tar.Header{Name: name, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime(), Format: tar.FormatPAX}
	switch {
	case info.IsDir():
		hdr.Typeflag, hdr.Name = tar.TypeDir, name+"/"
	case info.Mode().IsRegular():
		hdr.Typeflag, hdr.Size = tar.TypeReg, info.Size()
	default: // symlinks, FIFOs, devices and sockets are never sent
		return nil
	}
	if err := p.tw.WriteHeader(hdr); err != nil {
		return err
	}
	if hdr.Typeflag == tar.TypeDir {
		return nil
	}
	f, err := p.src.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.CopyN(p.tw, f, hdr.Size)
	return err
}

// unpackTemplate writes the template stream r into world, which needs n,
// by the rules CopyTemplate gives. It accepts directories and regular files
// only, with names inside the world that are not reserved, and exactly one
// jar; for needJar, nothing but the jar. The marker comes last.
func unpackTemplate(r io.Reader, world *os.Root, jar string, n need) error {
	u := unpacker{dst: world, jar: jar, need: n, skipped: map[string]bool{}}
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
	return world.WriteFile(templateMarker, nil, 0o644)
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
	name, err := entryName(hdr)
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
// world lacks it and it is not inside a skipped directory.
func (u *unpacker) copyMissing(name string, hdr *tar.Header, r io.Reader) error {
	if u.underSkipped(name) {
		return nil
	}
	missing, err := u.missing(name, hdr.Typeflag == tar.TypeDir)
	if errors.Is(err, fs.SkipDir) {
		u.skipped[name] = true
		return nil
	}
	if err != nil || !missing {
		return err
	}
	perm := fs.FileMode(hdr.Mode).Perm()
	if hdr.Typeflag == tar.TypeDir {
		return u.mkdir(name, perm)
	}
	return u.copyFile(name, perm, hdr.ModTime, r)
}

// entryName checks an entry's type and name: a directory or a regular file,
// a relative slash path inside the world, not reserved.
func entryName(hdr *tar.Header) (string, error) {
	if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
		return "", fmt.Errorf("type %q: only directories and regular files", hdr.Typeflag)
	}
	name := strings.TrimSuffix(hdr.Name, "/")
	if !fs.ValidPath(name) || name == "." || reserved(name) {
		return "", errors.New("not a name a template entry may have")
	}
	return name, nil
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

// missing reports whether the world lacks name. Where the world has a file
// and the template a directory, the directory is skipped: the world's own
// file wins.
func (u *unpacker) missing(name string, isDir bool) (bool, error) {
	have, err := u.dst.Lstat(name)
	switch {
	case err == nil && isDir && !have.IsDir():
		return false, fs.SkipDir
	case err == nil:
		return false, nil
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	}
	return false, err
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
	return u.copyFile(u.jar, fs.FileMode(hdr.Mode).Perm(), hdr.ModTime, r)
}

// mkdir makes a world directory with exactly perm, whatever the umask.
func (u *unpacker) mkdir(name string, perm fs.FileMode) error {
	if err := u.dst.Mkdir(name, perm); err != nil {
		return err
	}
	return u.dst.Chmod(name, perm)
}

// copyFile writes content into the world file name with perm and mtime. It
// writes a part file first and renames it over name, which replaces
// whatever name was, a symlink included, without following it.
func (u *unpacker) copyFile(name string, perm fs.FileMode, mtime time.Time, content io.Reader) error {
	part := name + partSuffix
	if err := u.dst.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := u.writePart(part, perm, content); err != nil {
		return err
	}
	if err := u.dst.Chtimes(part, mtime, mtime); err != nil {
		return err
	}
	return u.dst.Rename(part, name)
}

// writePart writes content into the new world file part, with exactly perm.
func (u *unpacker) writePart(part string, perm fs.FileMode, content io.Reader) error {
	out, err := u.dst.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, content); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return u.dst.Chmod(part, perm)
}
