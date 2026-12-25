package nodeapi

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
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
func Downloadable(u *url.URL) bool { return httpsFrom(u, downloadHosts...) }

func httpsFrom(u *url.URL, hosts ...string) bool {
	return u.Scheme == "https" && u.User == nil && slices.Contains(hosts, u.Host)
}

// URL is where the jar is.
func (d Download) URL() string { return d.url }

// File is the jar's name in the server's directory.
func (d Download) File() string { return d.file }

// Hash is what the jar must hash to, as ParseDownload takes it.
func (d Download) Hash() string { return d.hash }

// Content is a file a node may fetch into a server for its owner: a mod, a
// plugin or a pack from Modrinth. Only ParseContent makes one, so it is
// always https from Modrinth's own files, under a plain file name, with the
// SHA-512 it must have.
type Content struct {
	url    string
	file   string
	sha512 string
}

// FileInstall is a Content to put in the folder Dir of a server, which is
// made if it is missing.
type FileInstall struct {
	Content Content
	Dir     FilePath
	// Replaces is the file that goes once the new one is there, such as an
	// older version. The zero value means there is none: a file of the new
	// one's name is then never written over.
	Replaces FilePath
	Off      bool // it is there, but switched off
}

// Path is where the file goes.
func (f FileInstall) Path() (FilePath, error) {
	return f.Dir.Join(SwitchName(f.Content.File(), f.Off))
}

// contentHost is where Modrinth keeps its files.
const contentHost = "cdn.modrinth.com"

var sha512Pattern = regexp.MustCompile(`^[0-9a-f]{128}$`)

// ParseContent checks a download of rawURL to the file name file, a .jar or
// a .zip. sha512 is in lower-case hex.
func ParseContent(rawURL, file, sha512 string) (Content, error) {
	u, err := url.Parse(rawURL)
	name, nameErr := FilePath{}.Join(file)
	ext := path.Ext(file)
	switch {
	case err != nil:
		return Content{}, fmt.Errorf("%w: %w", ErrInvalidDownload, err)
	case !ContentDownloadable(u):
		return Content{}, fmt.Errorf("%w: URL %q", ErrInvalidDownload, rawURL)
	case nameErr != nil || strings.HasPrefix(file, ".") || ext != ".jar" && ext != ".zip":
		return Content{}, fmt.Errorf("%w: file name %q", ErrInvalidDownload, file)
	case !sha512Pattern.MatchString(sha512):
		return Content{}, fmt.Errorf("%w: hash %q", ErrInvalidDownload, sha512)
	}
	return Content{url: rawURL, file: name.Name(), sha512: sha512}, nil
}

// ContentDownloadable is Downloadable for a Content.
func ContentDownloadable(u *url.URL) bool { return httpsFrom(u, contentHost) }

// URL is where the file is.
func (c Content) URL() string { return c.url }

// File is the name the file gets.
func (c Content) File() string { return c.file }

// SHA512 is what the file must hash to, in lower-case hex.
func (c Content) SHA512() string { return c.sha512 }
