package nodeapi

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The longest path and name a FilePath may have, in bytes. A name leaves
// room for the suffix of the part file it is written to first.
const (
	maxFilePath = 1024
	maxFileName = 240
)

// FilePath names a file or folder in a server's own folder, by its slash
// path from there. Only ParseFilePath and Join make one, so a FilePath
// never leads out of that folder by its name. The zero value is the
// server's folder itself.
type FilePath struct {
	path string
}

// ErrInvalidFilePath is ParseFilePath's error.
var ErrInvalidFilePath = errors.New("not a file name cblstk allows")

// ParseFilePath reads a path as FilePath.String writes it.
func ParseFilePath(s string) (FilePath, error) {
	if s == "" {
		return FilePath{}, nil
	}
	ok := s != "." && len(s) <= maxFilePath && fs.ValidPath(s) && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, unicode.IsControl)
	for name := range strings.SplitSeq(s, "/") {
		ok = ok && len(name) <= maxFileName
	}
	if !ok {
		return FilePath{}, fmt.Errorf("%w: %q", ErrInvalidFilePath, s)
	}
	return FilePath{path: s}, nil
}

// Join is the path of name in the folder p.
func (p FilePath) Join(name string) (FilePath, error) {
	if name == "" || strings.Contains(name, "/") {
		return FilePath{}, fmt.Errorf("%w: %q", ErrInvalidFilePath, name)
	}
	if p.IsRoot() {
		return ParseFilePath(name)
	}
	return ParseFilePath(p.path + "/" + name)
}

func (p FilePath) String() string { return p.path }

// IsRoot reports whether p is the server's folder itself.
func (p FilePath) IsRoot() bool { return p.path == "" }

// Name is the last part of p, "" for the server's folder.
func (p FilePath) Name() string { return p.path[strings.LastIndexByte(p.path, '/')+1:] }

// Dir is the folder p is in. The server's folder is in itself.
func (p FilePath) Dir() FilePath {
	return FilePath{path: p.path[:max(0, strings.LastIndexByte(p.path, '/'))]}
}

// offSuffix ends the name of a file of content that is switched off, as
// launchers do it: no loader reads a file called so.
const offSuffix = ".disabled"

// SwitchedOff reports whether name is that of a file that is switched off.
func SwitchedOff(name string) bool { return strings.HasSuffix(name, offSuffix) }

// SwitchName is what the file called name is called once it is switched off,
// or on: name itself if it is that already.
func SwitchName(name string, off bool) string {
	name = strings.TrimSuffix(name, offSuffix)
	if off {
		name += offSuffix
	}
	return name
}

// MarshalText writes p as String does.
func (p FilePath) MarshalText() ([]byte, error) { return []byte(p.path), nil }

// UnmarshalText reads p as ParseFilePath does.
func (p *FilePath) UnmarshalText(text []byte) (err error) {
	*p, err = ParseFilePath(string(text))
	return err
}

// FileKind is what an entry of a folder is.
type FileKind string

// The file kinds.
const (
	KindFile   FileKind = "file"
	KindFolder FileKind = "folder"
	// KindOther is a link, a special file or a name cblstk does not allow:
	// it is listed, and never opened.
	KindOther FileKind = "other"
)

// FileEntry is one entry of a folder.
type FileEntry struct {
	Name    string
	Kind    FileKind
	Size    int64 // bytes of a file
	ModTime time.Time
}

// FileList is a folder's entries: folders first, then by name.
type FileList struct {
	Entries []FileEntry
	More    bool // there are more than the list holds
}

// FileSum is a file of a folder and what it hashes to.
type FileSum struct {
	Name   string
	Size   int64  // bytes
	SHA512 string // in lower-case hex
}

// WriteRule says what a write may replace. The zero value only makes a new
// file.
type WriteRule struct {
	Replace bool   // any file of that name
	Sum     string // only the file with this SHA-256, in lower-case hex
}

// FileSink gets a file's size and returns where its content goes, or an
// error that keeps it from being read.
type FileSink func(size int64) (io.Writer, error)

// Errors of the file methods, wrapped with context. ErrBusy and ErrRunning
// are among them too.
var (
	ErrNoFile      = errors.New("no such file or folder")
	ErrNotFile     = errors.New("not a file cblstk can open")
	ErrNotFolder   = errors.New("not a folder")
	ErrFileExists  = errors.New("there is a file or folder of that name already")
	ErrFileChanged = errors.New("the file has changed since it was opened")
	ErrFileTooBig  = errors.New("the file is too big")
	ErrNoSpace     = errors.New("too little free disk space")
)
