package world

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// maxDirectory caps what is read of an archive to learn what is in it: a
// directory takes many times its size in memory.
const maxDirectory = 16 << 20

var errDirectory = fmt.Errorf("the archive's directory has more than %d MB", maxDirectory>>20)

// Override is a file that a modpack brings along in its archive, and its
// place in the server.
type Override struct {
	Path nodeapi.FilePath
	file *zip.File
}

// Open reads the file. Its size is whatever comes out: what the archive says
// of it can be wrong.
func (o Override) Open() (io.ReadCloser, error) { return o.file.Open() }

// Overrides returns the files that a modpack's archive, of size bytes, has
// for a server, in the order to write them: a later one replaces one before.
// Any that can't be in a server, or is its jar, is an error, and so are more
// than most. The archive is read again when one is opened.
//
// An eula.txt is left out: whoever makes the server accepts the EULA.
func Overrides(archive io.ReaderAt, size int64, jar string, most int) ([]Override, error) {
	r := &directoryReader{r: archive, left: maxDirectory}
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	r.left = -1
	var list []Override
	for _, dir := range []string{"overrides/", "server-overrides/"} {
		for _, f := range z.File {
			o, ok, err := override(f, dir, jar)
			if err != nil {
				return nil, fmt.Errorf("the archive's %q: %w", f.Name, err)
			}
			if ok {
				list = append(list, o)
			}
		}
	}
	if len(list) > most {
		return nil, fmt.Errorf("the archive has more than %d files", most)
	}
	return list, nil
}

// override is f's place in a server; ok is false if f is not a file in dir.
func override(f *zip.File, dir, jar string) (o Override, ok bool, err error) {
	if strings.Contains(f.Name, `\`) { // some tools on Windows write these for /
		return Override{}, false, errors.New("a name with a backslash")
	}
	name, ok := strings.CutPrefix(f.Name, dir)
	if !ok {
		return Override{}, false, nil
	}
	p, err := nodeapi.ParseFilePath(strings.TrimSuffix(name, "/"))
	switch {
	case err != nil:
		return Override{}, false, err
	case TakenPath(p, jar):
		return Override{}, false, fmt.Errorf("%w: %q is cblstk's own", nodeapi.ErrInvalidFilePath, p)
	case f.Mode().IsDir() || p.String() == "eula.txt":
		return Override{}, false, nil
	case !f.Mode().IsRegular():
		return Override{}, false, errors.New("only directories and regular files")
	}
	return Override{Path: p, file: f}, true, nil
}

// ReservedPath reports whether p is, or is in, something with a Reserved
// name.
func ReservedPath(p nodeapi.FilePath) bool {
	return slices.ContainsFunc(strings.Split(p.String(), "/"), Reserved)
}

// TakenPath reports whether a modpack can't have p in a server with this jar:
// p is, or is in, something of cblstk's own or the jar.
func TakenPath(p nodeapi.FilePath, jar string) bool {
	return ReservedPath(p) || p.String() == jar || strings.HasPrefix(p.String(), jar+"/")
}

// directoryReader reads left bytes of r in all, or as many as asked for if
// left is negative.
type directoryReader struct {
	r    io.ReaderAt
	left int64
}

func (d *directoryReader) ReadAt(p []byte, off int64) (int, error) {
	if d.left < 0 {
		return d.r.ReadAt(p, off)
	}
	if int64(len(p)) > d.left {
		return 0, errDirectory
	}
	d.left -= int64(len(p))
	return d.r.ReadAt(p, off)
}
