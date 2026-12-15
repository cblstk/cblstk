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
	switch {
	case err != nil || name == ".":
		return err
	case Reserved(name) && d.IsDir():
		return fs.SkipDir
	case Reserved(name) || path.Base(name) == sessionLock:
		return nil
	}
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
