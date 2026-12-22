package nodeapi

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
)

// Download is a jar a node may fetch for a server: from where, under which
// file name, and the hash it must have. Only ParseDownload makes one, so a
// Download is always https from a host cblstk knows, into a plain file name.
type Download struct {
	url  string
	file string
	hash string
}

// ErrInvalidDownload is ParseDownload's error.
var ErrInvalidDownload = errors.New("not a download cblstk allows")

// downloadHosts are where the loaders publish their jars.
var downloadHosts = []string{
	"piston-data.mojang.com",
	"meta.fabricmc.net",
	"fill-data.papermc.io",
	"maven.minecraftforge.net",
	"maven.neoforged.net",
}

var (
	jarPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,123}\.jar$`)
	hashPattern = regexp.MustCompile(`^(sha1:[0-9a-f]{40}|sha256:[0-9a-f]{64})?$`)
)

// ParseDownload checks a download of rawURL to the file name file. hash is
// "sha1:" or "sha256:" and lower-case hex, or "" when the source publishes
// none.
func ParseDownload(rawURL, file, hash string) (Download, error) {
	u, err := url.Parse(rawURL)
	switch {
	case err != nil:
		return Download{}, fmt.Errorf("%w: %w", ErrInvalidDownload, err)
	case !Downloadable(u):
		return Download{}, fmt.Errorf("%w: URL %q", ErrInvalidDownload, rawURL)
	case !jarPattern.MatchString(file):
		return Download{}, fmt.Errorf("%w: file name %q", ErrInvalidDownload, file)
	case !hashPattern.MatchString(hash):
		return Download{}, fmt.Errorf("%w: hash %q", ErrInvalidDownload, hash)
	}
	return Download{url: rawURL, file: file, hash: hash}, nil
}

// Downloadable reports whether a node may fetch u: https, from one of the
// loaders' hosts. A node asks it again for every redirect.
func Downloadable(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && slices.Contains(downloadHosts, u.Host)
}

// URL is where the jar is.
func (d Download) URL() string { return d.url }

// File is the jar's name in the server's directory.
func (d Download) File() string { return d.file }

// Hash is what the jar must hash to, as ParseDownload takes it.
func (d Download) Hash() string { return d.hash }
