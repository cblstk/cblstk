package nodeapi

import (
	"fmt"
	"net/url"
)

// What a node takes of a modpack at most.
const (
	MaxPackArchive = 1 << 30 // bytes of the archive
	MaxPackSize    = 4 << 30 // bytes of all its files, downloaded or unpacked
	MaxPackFiles   = 20_000
)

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
