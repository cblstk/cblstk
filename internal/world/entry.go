package world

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

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const (
	// TemplateMarker, in a world directory, records that the template has
	// been copied into it: a start then asks the template only for the jar.
	TemplateMarker = ".cblstk-template-copied"
	// InstalledMarker, in a world directory, names the installer that last
	// ran there: a start runs any other one first.
	InstalledMarker = ".cblstk-installed"
	// ModpackMarker, in a world directory, has the nodeapi.PackMark of a
	// world that was updated. A backup has it too, so that a restored world is
	// known for what it is. A server's owner can read it.
	ModpackMarker = nodeapi.ModpackFile
	// PartSuffix marks a file still being written. It is renamed into place
	// once complete, so a write cut short never leaves half a file.
	PartSuffix = ".cblstk-part"
)

// Reserved reports whether an entry's base name is one cblstk itself uses in
// a world: the markers and part files are never sent or received.
func Reserved(name string) bool {
	base := path.Base(name)
	return base == TemplateMarker || base == InstalledMarker || strings.HasSuffix(base, PartSuffix)
}

// own reports whether base is a name that only cblstk gives to anything in a
// world.
func own(base string) bool { return Reserved(base) || base == ModpackMarker }

// MarkTemplateCopied writes the template marker into world.
func MarkTemplateCopied(world *os.Root) error {
	return world.WriteFile(TemplateMarker, nil, 0o644)
}

// EntryName checks an archive entry's type and name: a directory or a
// regular file, a relative slash path inside the world, not reserved. It
// returns the name without a trailing slash.
func EntryName(hdr *tar.Header) (string, error) {
	if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
		return "", fmt.Errorf("type %q: only directories and regular files", hdr.Typeflag)
	}
	name := strings.TrimSuffix(hdr.Name, "/")
	if !fs.ValidPath(name) || name == "." || Reserved(name) {
		return "", errors.New("not a name an archive entry may have")
	}
	return name, nil
}

// Add writes the entry name of src, described by info, to tw if it is a
// directory or a regular file, and reports whether it did: symlinks, FIFOs,
// devices and sockets are never written, and no link is followed. Only the
// permission bits go with an entry; the owner never does.
func Add(tw *tar.Writer, src *os.Root, name string, info fs.FileInfo) (bool, error) {
	hdr := &tar.Header{Name: name, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime(), Format: tar.FormatPAX}
	switch {
	case info.IsDir():
		hdr.Typeflag, hdr.Name = tar.TypeDir, name+"/"
	case info.Mode().IsRegular():
		hdr.Typeflag, hdr.Size = tar.TypeReg, info.Size()
	default:
		return false, nil
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return false, err
	}
	if hdr.Typeflag == tar.TypeDir {
		return true, nil
	}
	f, err := src.Open(name)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	_, err = io.CopyN(tw, f, hdr.Size)
	return err == nil, err
}

// Mkdir makes the directory name in world with exactly perm, whatever the
// umask.
func Mkdir(world *os.Root, name string, perm fs.FileMode) error {
	if err := world.Mkdir(name, perm); err != nil {
		return err
	}
	return world.Chmod(name, perm)
}

// CopyFile writes content into the file name in world with exactly perm and
// mtime. It writes a part file first and renames it over name, which
// replaces whatever name was, a symlink included, without following it. A
// copy that fails leaves name as it was, and no part file.
func CopyFile(world *os.Root, name string, perm fs.FileMode, mtime time.Time, content io.Reader) error {
	part := name + PartSuffix
	if err := world.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := writePart(world, part, perm, content)
	if err == nil {
		err = world.Chtimes(part, mtime, mtime)
	}
	if err == nil {
		err = world.Rename(part, name)
	}
	if err != nil {
		_ = world.Remove(part) // half a file is of no use, and may be large
	}
	return err
}

// writePart writes content into the new file part, with exactly perm.
func writePart(world *os.Root, part string, perm fs.FileMode, content io.Reader) error {
	out, err := world.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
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
	return world.Chmod(part, perm)
}
