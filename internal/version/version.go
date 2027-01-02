// Package version reports which build of cblstk is running.
//
// Everything comes from the build info the Go toolchain embeds: the module
// version (set from the git tag or a pseudo-version since Go 1.24) and the
// vcs.* settings. There are no -ldflags to keep in sync.
package version

import (
	"runtime/debug"
	"strings"
)

const shortRevision = 12

// Homepage is where cblstk's source is and its maintainers are reached. The panel
// links to it: who changes cblstk and lets others use it puts their own here, as
// section 13 of the AGPL asks them to offer their source.
const Homepage = "https://git.h0stb3rry.org/cblstk/cblstk"

// UserAgent is what cblstk calls itself when it asks the loaders' sources for
// something: the software, and where its maintainers are reached.
const UserAgent = "cblstk (" + Homepage + ")"

// Info describes the running build.
type Info struct {
	Version  string // module version, or "dev" for an unversioned build
	Revision string // full commit hash, empty when unknown
	Time     string // commit time in RFC 3339, empty when unknown
	Modified bool   // the working tree had uncommitted changes
}

// Get returns the Info of the running binary.
func Get() Info {
	bi, _ := debug.ReadBuildInfo() // bi is nil when ok is false
	return fromBuildInfo(bi)
}

// String formats the Info on one line, for example
// "cblstk v0.1.0 (commit 0123456789ab, built from 2026-12-08T22:00:00Z)".
func (i Info) String() string {
	var b strings.Builder
	b.WriteString("cblstk ")
	b.WriteString(i.Version)
	if i.Revision == "" {
		return b.String()
	}
	b.WriteString(" (commit ")
	b.WriteString(i.Revision[:min(len(i.Revision), shortRevision)])
	if i.Modified {
		b.WriteString("-dirty")
	}
	if i.Time != "" {
		b.WriteString(", built from ")
		b.WriteString(i.Time)
	}
	b.WriteString(")")
	return b.String()
}

func fromBuildInfo(bi *debug.BuildInfo) Info {
	info := Info{Version: "dev"}
	if bi == nil {
		return info
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		info.Version = v
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			info.Revision = s.Value
		case "vcs.time":
			info.Time = s.Value
		case "vcs.modified":
			info.Modified = s.Value == "true"
		}
	}
	return info
}
