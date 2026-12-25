package nodeapi

import (
	"fmt"
	"net/url"
	"strings"
)

// What a node takes of a modpack at most.
const (
	MaxPackArchive = 1 << 30 // bytes of the archive
	MaxPackSize    = 4 << 30 // bytes of all its files, downloaded or unpacked
	MaxPackFiles   = 20_000
)

// ModpackFile is the file in a server's folder that has its PackMark. It goes
// where the world goes, also into backups. A server that was never updated has
// none.
const ModpackFile = ".cblstk-modpack"

// PackMark says which versions of its modpack a server's files are of, as
// PackUpdate names them.
type PackMark struct {
	Version string // "" for the one the server was made of
	Next    string // the one that they are being changed to; "" if all are of Version
}

// ParsePackMark reads what String wrote. Text of any other kind gives a mark
// whose versions are none.
func ParsePackMark(text string) PackMark {
	version, next, _ := strings.Cut(text, " ")
	return PackMark{Version: version, Next: next}
}

func (m PackMark) String() string {
	if m.Next == "" {
		return m.Version
	}
	return m.Version + " " + m.Next
}

// Modpack is what a node makes a new server of, besides its jar: an archive
// from Modrinth, and the files that the archive's index names. Only
// ParseModpack makes one.
type Modpack struct {
	url    string
	sha512 string
	files  []FileInstall
}

// ParseModpack checks a modpack whose archive is at rawURL and hashes to
// sha512, in lower-case hex. files replace nothing: the server is new.
func ParseModpack(rawURL, sha512 string, files []FileInstall) (Modpack, error) {
	u, err := url.Parse(rawURL)
	switch {
	case err != nil:
		return Modpack{}, fmt.Errorf("%w: %w", ErrInvalidDownload, err)
	case !ContentDownloadable(u):
		return Modpack{}, fmt.Errorf("%w: URL %q", ErrInvalidDownload, rawURL)
	case !sha512Pattern.MatchString(sha512):
		return Modpack{}, fmt.Errorf("%w: hash %q", ErrInvalidDownload, sha512)
	case len(files) > MaxPackFiles:
		return Modpack{}, fmt.Errorf("%w: more than %d files", ErrInvalidDownload, MaxPackFiles)
	}
	for _, f := range files {
		if _, err := f.Path(); err != nil {
			return Modpack{}, err
		}
		if !f.Replaces.IsRoot() {
			return Modpack{}, fmt.Errorf("%w: a modpack replaces %q", ErrInvalidDownload, f.Replaces)
		}
	}
	return Modpack{url: rawURL, sha512: sha512, files: files}, nil
}

// URL is where the archive is.
func (m Modpack) URL() string { return m.url }

// SHA512 is what the archive must hash to, in lower-case hex.
func (m Modpack) SHA512() string { return m.sha512 }

// Files are the files that don't come in the archive.
func (m Modpack) Files() []FileInstall { return m.files }

// PackUpdate is what changes when a server gets another version of its
// modpack. A file that both have stays as it is on the server; one that
// differs is replaced, and kept under another name if somebody changed it.
type PackUpdate struct {
	From Modpack // all of the version that the server has
	// To is the new version, less the content that the server's owner has
	// removed. What they switched off is Off.
	To      Modpack
	Version string     // names To in the server's folder
	Gone    []PackFile // what goes besides the files of From
	Backup  bool       // first, and without it nothing is updated
}

// PackFile is a file in a server's folder that an update of its modpack
// removes, if it still is what it was.
type PackFile struct {
	Path   FilePath
	SHA512 string // in lower-case hex
	Aside  bool   // it is kept, under another name
}
