package modrinth

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// ID is what Modrinth calls a project or a version. Only ParseID makes one
// from outside, so an ID is always safe in a URL.
type ID string

var idPattern = regexp.MustCompile(`^[0-9A-Za-z]{8}$`)

// ErrInvalidID is ParseID's error.
var ErrInvalidID = errors.New("not a Modrinth ID")

// ParseID reads a project's or a version's ID.
func ParseID(s string) (ID, error) {
	if !idPattern.MatchString(s) {
		return "", fmt.Errorf("%w: %q", ErrInvalidID, s)
	}
	return ID(s), nil
}

// Kind is a kind of content.
type Kind string

// The kinds of content a server can have.
const (
	Mod          Kind = "mod"
	Plugin       Kind = "plugin"
	DataPack     Kind = "datapack"
	ResourcePack Kind = "resourcepack"
)

// Modpack is a kind of content that a new server is made from, and that no
// server takes later. Its Target has no loader and no Minecraft version: a
// pack brings its own.
const Modpack Kind = "modpack"

// ErrUnknownKind is ParseKind's error, also for a kind that a loader does
// not take.
var ErrUnknownKind = errors.New("unknown kind of content")

// Kinds returns the kinds of content a server on l takes, its code first.
func Kinds(l loaders.Loader) []Kind {
	switch l {
	case loaders.Fabric, loaders.Forge, loaders.NeoForge:
		return []Kind{Mod, DataPack, ResourcePack}
	case loaders.Paper:
		return []Kind{Plugin, DataPack, ResourcePack}
	case loaders.Vanilla:
		return []Kind{DataPack, ResourcePack}
	}
	return nil
}

// ParseKind reads the name of a kind that a server on l takes.
func ParseKind(l loaders.Loader, s string) (Kind, error) {
	if k := Kind(s); slices.Contains(Kinds(l), k) {
		return k, nil
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownKind, s)
}

// ext is how the names of a kind's files end.
func (k Kind) ext() string {
	if k == Mod || k == Plugin {
		return ".jar"
	}
	return ".zip"
}

// IsFile reports whether a file called name can be content of kind k, also
// if it is switched off.
func (k Kind) IsFile(name string) bool {
	return path.Ext(nodeapi.SwitchName(name, false)) == k.ext()
}

// Target is what content is looked for: a kind of it, for a server's loader
// and Minecraft version.
type Target struct {
	Kind   Kind
	Loader loaders.Loader
	Game   string
}

// loaders are what Modrinth calls the loaders whose files t can use, or for
// modpacks the ones that cblstk can install.
func (t Target) loaders() []string {
	switch t.Kind {
	case Mod:
		return []string{string(t.Loader)}
	case Plugin:
		return []string{"paper", "spigot", "bukkit"}
	case DataPack:
		return []string{"datapack"}
	case ResourcePack:
		return []string{"minecraft"}
	case Modpack: // all but Quilt
		return []string{string(loaders.Fabric), string(loaders.Forge), string(loaders.NeoForge)}
	}
	return nil
}
