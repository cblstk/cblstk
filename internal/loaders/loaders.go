package loaders

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// Loader is the software a server runs.
type Loader string

// The loaders cblstk can install.
const (
	Vanilla  Loader = "vanilla"
	Fabric   Loader = "fabric"
	Paper    Loader = "paper"
	Forge    Loader = "forge"
	NeoForge Loader = "neoforge"
)

var (
	// ErrUnknownLoader is ParseLoader's error.
	ErrUnknownLoader = errors.New("unknown loader")
	// ErrNoBuild means a loader has nothing to install for a version.
	ErrNoBuild = errors.New("the loader has no build for that Minecraft version")
)

// All returns every loader, in the order a form shows them.
func All() []Loader { return []Loader{Vanilla, Fabric, Paper, Forge, NeoForge} }

// ParseLoader reads a loader's name.
func ParseLoader(s string) (Loader, error) {
	if l := Loader(s); slices.Contains(All(), l) {
		return l, nil
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownLoader, s)
}

// Pinned is one exact thing to run: a loader, a Minecraft version and the
// loader's build for it.
type Pinned struct {
	Loader Loader
	Game   string
	Build  string // "" for Vanilla; Fabric's is <loader>+<installer>, Paper's a number
}

// Channel is how finished a loader says a build is.
type Channel string

// The channels. The zero value is none of them, so that a build nobody looked
// at does not pass for a stable one.
const (
	Stable        Channel = "stable"
	Unrecommended Channel = "unrecommended" // Forge's latest, while it recommends none
	Beta          Channel = "beta"
	Alpha         Channel = "alpha"
)

// Resolved is a build that can be installed.
type Resolved struct {
	Pinned   Pinned
	Download nodeapi.Download
	Channel  Channel
}

func (p Pinned) String() string {
	return strings.TrimSpace(string(p.Loader) + " " + p.Game + " " + p.Build)
}

// Files returns the file name p's jar is kept under. For Forge and NeoForge
// that jar is an installer, and argsFile is what it leaves in the server's
// directory to start the server from; for the others argsFile is "".
func (p Pinned) Files() (jar, argsFile string) {
	switch p.Loader {
	case Vanilla:
		return "minecraft-server-" + p.Game + ".jar", ""
	case Fabric:
		return "fabric-server-" + p.Game + "-" + p.Build + ".jar", ""
	case Paper:
		return "paper-" + p.Game + "-" + p.Build + ".jar", ""
	case Forge:
		return forgeInstaller(p.Game, p.Build), "libraries" + forgeDir + p.Game + "-" + p.Build + "/unix_args.txt"
	case NeoForge:
		return neoForgeInstaller(p.Build), "libraries" + neoForgeDir + p.Build + "/unix_args.txt"
	}
	return "", ""
}

// jarNames matches the names Files gives, for every loader.
var jarNames = regexp.MustCompile(`^(minecraft-server-[0-9][^/]*|fabric-server-[0-9][^/]*-[^/]+|paper-[0-9][^/]*-[0-9]+|(neo)?forge-[0-9][^/]*-installer)\.jar$`)

// IsJar reports whether name is one that cblstk gives a jar it installs, so
// that one an upgrade left behind can be told from the owner's own.
func IsJar(name string) bool { return jarNames.MatchString(name) }

// source is how one loader is looked up.
type source struct {
	oldest string // the first Minecraft version it is offered for
	// games returns the versions it has, or nil for all of Mojang's.
	games func(ctx context.Context) ([]string, error)
	// pin returns the build to install for a version the source has: the
	// latest of the most finished channel it has any in.
	pin pinFunc
	// exact returns the build id of a version the source has, as a modpack
	// names it, or ErrNoBuild. It is nil for a loader no pack names.
	exact func(ctx context.Context, game, id string) (build, error)
}

type pinFunc func(ctx context.Context, game string) (build, error)

// build is one build of a loader.
type build struct {
	id      string // Pinned.Build
	channel Channel
	url     string
	hash    string // as nodeapi.ParseDownload takes it
}

func (c *Client) source(l Loader) (source, error) {
	switch l {
	case Vanilla:
		return source{oldest: "1.2.5", pin: c.pinVanilla, exact: c.exactVanilla}, nil
	case Fabric:
		return source{oldest: "1.14", games: c.fabricGames, pin: c.pinFabric, exact: c.exactFabric}, nil
	case Paper:
		return source{oldest: "1.7.10", games: c.paperGames, pin: c.pinPaper}, nil
	case Forge: // older ones start without an args file
		return source{oldest: "1.17", games: c.forgeGames, pin: c.pinForge, exact: c.exactForge}, nil
	case NeoForge:
		return source{oldest: "1.20.2", games: c.neoForgeGames, pin: c.pinNeoForge, exact: c.exactNeoForge}, nil
	}
	return source{}, fmt.Errorf("%w: %q", ErrUnknownLoader, l)
}

// Versions returns the Minecraft releases l can be installed for, newest
// first. It never returns an empty list without an error.
func (c *Client) Versions(ctx context.Context, l Loader) ([]string, error) {
	src, err := c.source(l)
	if err != nil {
		return nil, err
	}
	list, err := c.versions(ctx, src)
	if err != nil {
		return nil, fmt.Errorf("versions of %s: %w", l, err)
	}
	return list, nil
}

func (c *Client) versions(ctx context.Context, src source) ([]string, error) {
	releases, err := c.releases(ctx)
	if err != nil {
		return nil, err
	}
	var has []string
	if src.games != nil {
		if has, err = src.games(ctx); err != nil {
			return nil, err
		}
	}
	var list []string
	for _, r := range releases {
		if src.games == nil || slices.Contains(has, r.ID) {
			list = append(list, r.ID)
		}
		if r.ID == src.oldest {
			break
		}
	}
	if len(list) == 0 {
		return nil, errors.New("the source lists no version")
	}
	return list, nil
}

// Resolve pins l's build for the Minecraft version game: the latest of the
// most finished channel there is one in, which the caller must check.
// ErrNoBuild means there is none.
func (c *Client) Resolve(ctx context.Context, l Loader, game string) (Resolved, error) {
	r, err := c.resolve(ctx, l, game, func(src source) pinFunc { return src.pin })
	if err != nil {
		return Resolved{}, fmt.Errorf("%s for Minecraft %q: %w", l, game, err)
	}
	return r, nil
}

// Pin is Resolve for the build a modpack names, as the loader numbers its
// own: Fabric's loader (with Fabric's latest stable installer), Forge's or
// NeoForge's build, and "" for Vanilla. It also takes a Pinned's Build, and
// returns that Pinned again. No pack names a build of Paper.
// ErrNoBuild means the loader has no such build for game. Channel says how
// finished the loader calls it, which a pack's author has already chosen.
func (c *Client) Pin(ctx context.Context, l Loader, game, id string) (Resolved, error) {
	r, err := c.resolve(ctx, l, game, func(src source) pinFunc {
		if src.exact == nil || id != "" && !versionPattern.MatchString(id) {
			return func(context.Context, string) (build, error) { return build{}, ErrNoBuild }
		}
		return func(ctx context.Context, game string) (build, error) { return src.exact(ctx, game, id) }
	})
	if err != nil {
		return Resolved{}, fmt.Errorf("%s %q for Minecraft %q: %w", l, id, game, err)
	}
	return r, nil
}

// resolve pins the build that pinOf, given l's source, picks for game.
func (c *Client) resolve(ctx context.Context, l Loader, game string, pinOf func(source) pinFunc) (Resolved, error) {
	src, err := c.source(l)
	if err != nil {
		return Resolved{}, err
	}
	list, err := c.versions(ctx, src)
	if err != nil {
		return Resolved{}, err
	}
	if !slices.Contains(list, game) {
		return Resolved{}, ErrNoBuild
	}
	b, err := pinOf(src)(ctx, game)
	if err != nil {
		return Resolved{}, err
	}
	p := Pinned{Loader: l, Game: game, Build: b.id}
	jar, _ := p.Files()
	d, err := nodeapi.ParseDownload(b.url, jar, b.hash)
	return Resolved{Pinned: p, Download: d, Channel: b.channel}, err
}

// Newer reports whether to is an upgrade of from: the same loader, for a
// later Minecraft release, or a later build for the same one.
func (c *Client) Newer(ctx context.Context, from, to Pinned) (bool, error) {
	if from.Loader != to.Loader {
		return false, nil
	}
	if from.Game == to.Game {
		return compareBuilds(from.Build, to.Build) < 0, nil
	}
	older, err := c.release(ctx, from.Game)
	if err != nil {
		return false, err
	}
	newer, err := c.release(ctx, to.Game)
	if err != nil {
		return false, err
	}
	return newer.Released.After(older.Released), nil
}

var numberPattern = regexp.MustCompile(`[0-9]+`)

// compareBuilds orders two builds of a loader by the numbers in them.
func compareBuilds(a, b string) int {
	return slices.CompareFunc(numberPattern.FindAllString(a, -1), numberPattern.FindAllString(b, -1), func(x, y string) int {
		x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
		return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y))
	})
}
