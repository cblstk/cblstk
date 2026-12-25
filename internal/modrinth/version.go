package modrinth

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// Side is who needs a project's content: the server, its players, or both.
type Side int

// The sides, by how much they ask of players. SideUnknown means the project
// does not say.
const (
	SideUnknown Side = iota
	SideClient       // only players: it does nothing on a server
	SideServer       // only the server
	SideAny          // the server, and players may have it too
	SidePlayers      // players, and the server may have it too
	SideBoth         // the server and every player
)

// sides are Modrinth's environments.
var sides = map[string]Side{
	"server_only":                   SideServer,
	"dedicated_server_only":         SideServer,
	"server_only_client_optional":   SideAny,
	"client_or_server":              SideAny,
	"client_or_server_prefers_both": SideAny,
	"client_and_server":             SideBoth,
	"client_only_server_optional":   SidePlayers,
	"client_only":                   SideClient,
	"singleplayer_only":             SideClient,
}

// sideOf is the side of a project whose versions have environments. When
// they differ, it is the one that asks most of players: better to be told
// once too often that they need it.
func sideOf(environments []string) Side {
	side := SideUnknown
	for _, e := range environments {
		side = max(side, sides[e])
	}
	return side
}

// Project is something Modrinth has, in one or more versions.
type Project struct {
	ID          ID
	Title       string
	Description string
	Side        Side
	Downloads   int
	Followers   int
	Created     time.Time // zero if Modrinth doesn't say, as Updated is
	Updated     time.Time
	Icon        Image  // zero if it has none
	Author      string // whose it is, as a search says; otherwise ""
}

// URL is the project's page, for people.
func (p Project) URL() string { return "https://modrinth.com/project/" + string(p.ID) }

// ProjectOfFile returns the project that the file at rawURL, on Modrinth's
// own host, is of.
func ProjectOfFile(rawURL string) (ID, bool) { return idInPath(rawURL, 2) }

// VersionOfFile returns the version that the file at rawURL, on Modrinth's
// own host, is of. The addresses of older files don't say it.
func VersionOfFile(rawURL string) (ID, bool) { return idInPath(rawURL, 4) }

// idInPath returns the ID at place i of the path of a file at rawURL: "",
// data, the project, versions, the version, the file.
func idInPath(rawURL string, i int) (ID, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || !nodeapi.ContentDownloadable(u) {
		return "", false
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) < 6 || parts[1] != "data" || parts[3] != "versions" {
		return "", false
	}
	id, err := ParseID(parts[i])
	return id, err == nil
}

// Channel is how finished a version is.
type Channel string

// The channels.
const (
	Release Channel = "release"
	Beta    Channel = "beta"
	Alpha   Channel = "alpha"
)

// Version is one version of a project.
type Version struct {
	ID        ID
	Project   ID
	Number    string // as its author writes it
	Channel   Channel
	Published time.Time
	Needs     []Dependency
	Changelog string   // its author's Markdown, in a History only
	Loaders   []string // what it is for, as Modrinth names them
	Games     []string // the Minecraft versions it is for
	files     []file
	archive   archive // if it is a modpack's
}

// archive is a modpack's .mrpack file. Pack checks where it is.
type archive struct {
	url    string
	sha512 string
	size   int64
}

// has reports whether v has a file for content of kind k.
func (v Version) has(k Kind) bool {
	if k == Modpack {
		return v.archive != archive{}
	}
	_, ok := v.File(k)
	return ok
}

// Dependency is what a version says about another project.
type Dependency struct {
	Project  ID // "" if only Version is known
	Version  ID // "" for any
	Conflict bool
}

// file is one file of a version.
type file struct {
	content nodeapi.Content
	sha1    string
	size    int64
	primary bool
}

// File is what to download for a version.
type File struct {
	nodeapi.Content
	SHA1 string // in lower-case hex: what Minecraft wants for a resource pack
	Size int64  // bytes, as Modrinth says
}

// File returns v's file for content of kind k: its main one, or else the
// first of that kind. ok is false if it has none.
func (v Version) File(k Kind) (f File, ok bool) {
	fits := slices.DeleteFunc(slices.Clone(v.files), func(f file) bool { return !k.IsFile(f.content.File()) })
	if len(fits) == 0 {
		return File{}, false
	}
	best := fits[max(0, slices.IndexFunc(fits, func(f file) bool { return f.primary }))]
	return File{Content: best.content, SHA1: best.sha1, Size: best.size}, true
}

// Newest returns the version of list to install when nobody picks one: the
// newest release, or without a release the newest. ok is false if the list is
// empty.
func Newest(list []Version) (v Version, ok bool) {
	if len(list) == 0 {
		return Version{}, false
	}
	return list[max(0, slices.IndexFunc(list, func(v Version) bool { return v.Channel == Release }))], true
}
