package world

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// limits bound what one restore may unpack.
type limits struct {
	entries int64 // archive entries
	bytes   int64 // bytes of regular files, all together
}

// restoreLimits are Restore's caps: far above any real world, but finite.
var restoreLimits = limits{entries: 1_000_000, bytes: 64 << 30}

// maxTail caps the bytes after the end of the tar stream: tar pads its
// stream to a record of 10 KiB, and anything far longer is not a backup.
const maxTail = 64 << 10

// Restore replaces world's content with the backup r holds, a gzipped tar
// stream as Pack writes it. It empties world first, then unpacks the
// backup with the template copy's rules: directories and regular files
// only, names inside the world that are not reserved, every file through
// a part file. A backup of more than 1 000 000 entries or 64 GiB, or one
// whose checksum fails, is refused. The template marker is written last,
// so the next start asks the template only for the jar. A restore that
// fails leaves a world that is partly emptied or partly restored, with no
// marker: restoring again starts over.
func Restore(r io.Reader, world *os.Root) error {
	return restore(r, world, restoreLimits)
}

func restore(r io.Reader, world *os.Root, lim limits) error {
	if err := empty(world); err != nil {
		return fmt.Errorf("empty the world: %w", err)
	}
	if err := read(r, lim, func(hdr *tar.Header, content io.Reader) error { return unpackEntry(hdr, content, world) }); err != nil {
		return err
	}
	return MarkTemplateCopied(world)
}

// Check reads r to its end and says whether it is a whole backup, by the same
// rules as Restore but without a world: what is left for Restore to refuse is a
// file in a directory that the backup lacks, and the like.
func Check(r io.Reader) error {
	return read(r, restoreLimits, func(hdr *tar.Header, _ io.Reader) error {
		_, err := EntryName(hdr)
		return err
	})
}

// read gives entry every entry of the backup r and its content, within lim, and
// reads r to its end.
func read(r io.Reader, lim limits, entry func(hdr *tar.Header, content io.Reader) error) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if err := readEntries(tar.NewReader(gz), lim, entry); err != nil {
		return err
	}
	return checkTail(gz)
}

// empty removes every entry of world, without following any link.
func empty(world *os.Root) error {
	entries, err := fs.ReadDir(world.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := world.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// readEntries gives entry every entry of tr, within lim.
func readEntries(tr *tar.Reader, lim limits, entry func(*tar.Header, io.Reader) error) error {
	var entries, size int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		if entries++; entries > lim.entries {
			return fmt.Errorf("backup: more than %d entries", lim.entries)
		}
		if size += hdr.Size; size > lim.bytes {
			return fmt.Errorf("backup: more than %d bytes", lim.bytes)
		}
		if err := entry(hdr, tr); err != nil {
			return fmt.Errorf("backup entry %q: %w", hdr.Name, err)
		}
	}
}

// unpackEntry writes one entry, whose content r holds, into world.
func unpackEntry(hdr *tar.Header, r io.Reader, world *os.Root) error {
	name, err := EntryName(hdr)
	if err != nil {
		return err
	}
	perm := fs.FileMode(hdr.Mode).Perm()
	if hdr.Typeflag == tar.TypeDir {
		return Mkdir(world, name, perm)
	}
	return CopyFile(world, name, perm, hdr.ModTime, r)
}

// checkTail reads what gz holds after the tar stream, at most maxTail
// bytes, which is how its checksum is checked.
func checkTail(gz *gzip.Reader) error {
	n, err := io.Copy(io.Discard, io.LimitReader(gz, maxTail+1))
	switch {
	case err != nil:
		return fmt.Errorf("backup: %w", err)
	case n > maxTail:
		return errors.New("backup: data after the archive")
	}
	return nil
}
