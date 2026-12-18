package world

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
)

// sessionLock is the lock file Minecraft holds in each of its worlds while
// it runs. A backup leaves it out: it means nothing to the next start.
const sessionLock = "session.lock"

// Pack writes world to w as a gzipped PAX tar stream: its directories and
// regular files, each with its permission bits and modification time.
// Session locks, the template marker and part files are left out, and so
// is whatever is neither a directory nor a regular file, symlinks
// included, which log names. No link is ever followed.
func Pack(world *os.Root, w io.Writer, log *slog.Logger) error {
	gz := gzip.NewWriter(w)
	p := packer{src: world, tw: tar.NewWriter(gz), log: log}
	if err := fs.WalkDir(world.FS(), ".", p.walk); err != nil {
		return fmt.Errorf("pack the world: %w", err)
	}
	if err := p.tw.Close(); err != nil {
		return fmt.Errorf("pack the world: %w", err)
	}
	return gz.Close()
}

// packer writes one world's entries to a tar stream.
type packer struct {
	src *os.Root
	tw  *tar.Writer
	log *slog.Logger
}

// walk adds one world entry; fs.WalkDir calls it for every entry.
func (p packer) walk(name string, d fs.DirEntry, err error) error {
	if err != nil || name == "." {
		return err
	}
	if left, err := leftOut(name, d.IsDir()); left {
		return err
	}
	return p.add(name, d)
}

// leftOut reports whether a backup leaves name out: a reserved name, with
// all a reserved directory holds (fs.SkipDir), and session locks.
func leftOut(name string, dir bool) (bool, error) {
	switch {
	case Reserved(name) && dir:
		return true, fs.SkipDir
	case Reserved(name) || path.Base(name) == sessionLock:
		return true, nil
	}
	return false, nil
}

// add writes one entry, and logs one it leaves out for its type.
func (p packer) add(name string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	added, err := Add(p.tw, p.src, name, info)
	if err == nil && !added {
		p.log.Warn("backup leaves out what is neither a directory nor a regular file", "name", name, "mode", info.Mode().String())
	}
	return err
}
