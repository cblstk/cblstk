package loaders

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
)

// Where Forge and NeoForge publish their installers.
const (
	forgeMaven    = "https://maven.minecraftforge.net"
	neoForgeMaven = "https://maven.neoforged.net/releases"
)

// parseForge returns the build of Forge to install for each Minecraft
// version it has: the recommended one, else the latest.
func parseForge(data []byte) (map[string]build, error) {
	var promotions struct {
		Promos map[string]string `json:"promos"` // by <game>-latest and <game>-recommended
	}
	if err := json.Unmarshal(data, &promotions); err != nil {
		return nil, fmt.Errorf("forge's promotions: %w", err)
	}
	builds := map[string]build{}
	for _, kind := range []struct {
		suffix  string
		channel Channel
	}{{"-latest", Unrecommended}, {"-recommended", Stable}} {
		for name, id := range promotions.Promos {
			game, ok := strings.CutSuffix(name, kind.suffix)
			if ok && versionPattern.MatchString(game) && versionPattern.MatchString(id) {
				builds[game] = build{id: id, channel: kind.channel}
			}
		}
	}
	if len(builds) == 0 {
		return nil, errors.New("forge lists no build")
	}
	return builds, nil
}

// neoForgePattern is a NeoForge build: 21.1.268 is for Minecraft 1.21.1, and
// 26.4.1.5-beta for 26.4.1. Builds for snapshots look otherwise.
var neoForgePattern = regexp.MustCompile(`^([0-9]{1,9})\.([0-9]{1,9})\.(?:([0-9]{1,9})\.)?[0-9]{1,9}(-beta)?$`)

// neoForgeGame returns the Minecraft release a NeoForge build is for, and
// whether the build is a beta. ok is false for a snapshot's build.
func neoForgeGame(build string) (game string, beta, ok bool) {
	m := neoForgePattern.FindStringSubmatch(build)
	if m == nil {
		return "", false, false
	}
	major, minor, patch := m[1], m[2], m[3]
	if patch == "" {
		major, minor, patch = "1", major, minor
	}
	game = major + "." + minor
	if patch != "0" {
		game += "." + patch
	}
	return game, m[4] != "", true
}

// parseNeoForge returns the build of NeoForge to install for each Minecraft
// version it has: the latest that is not a beta, else the latest.
func parseNeoForge(data []byte) (map[string]build, error) {
	var metadata struct {
		Versions []string `xml:"versioning>versions>version"`
	}
	if err := xml.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("neoforge's versions: %w", err)
	}
	stable, betas := map[string]build{}, map[string]build{}
	for _, id := range metadata.Versions {
		game, beta, ok := neoForgeGame(id)
		if !ok {
			continue
		}
		latest, channel := stable, Stable
		if beta {
			latest, channel = betas, Beta
		}
		if compareBuilds(id, latest[game].id) > 0 {
			latest[game] = build{id: id, channel: channel}
		}
	}
	maps.Copy(betas, stable)
	if len(betas) == 0 {
		return nil, errors.New("neoforge lists no build")
	}
	return betas, nil
}

func (c *Client) forgeBuilds(ctx context.Context) (map[string]build, error) {
	return cached(ctx, c, c.ForgeFiles+"/net/minecraftforge/forge/promotions_slim.json", parseForge)
}

func (c *Client) neoForgeBuilds(ctx context.Context) (map[string]build, error) {
	return cached(ctx, c, c.NeoForgeMaven+"/net/neoforged/neoforge/maven-metadata.xml", parseNeoForge)
}

func (c *Client) forgeGames(ctx context.Context) ([]string, error) {
	builds, err := c.forgeBuilds(ctx)
	return slices.Collect(maps.Keys(builds)), err
}

func (c *Client) neoForgeGames(ctx context.Context) ([]string, error) {
	builds, err := c.neoForgeBuilds(ctx)
	return slices.Collect(maps.Keys(builds)), err
}

func (c *Client) pinForge(ctx context.Context, game string) (build, error) {
	builds, err := c.forgeBuilds(ctx)
	if err != nil {
		return build{}, err
	}
	return c.forgeDownload(ctx, game, builds[game])
}

// exactForge is Forge's build id for game. It is stable if Forge recommends
// it, which it does for one build of a version at most.
func (c *Client) exactForge(ctx context.Context, game, id string) (build, error) {
	builds, err := c.forgeBuilds(ctx)
	if err != nil {
		return build{}, err
	}
	b := build{id: id, channel: Unrecommended}
	if builds[game] == (build{id: id, channel: Stable}) {
		b.channel = Stable
	}
	return c.forgeDownload(ctx, game, b)
}

// forgeDownload is b with the URL and hash of its installer for game.
func (c *Client) forgeDownload(ctx context.Context, game string, b build) (build, error) {
	path := forgeDir + game + "-" + b.id + "/" + forgeInstaller(game, b.id)
	b.url = forgeMaven + path
	var err error
	b.hash, err = c.sha1(ctx, c.ForgeMaven+path)
	return b, err
}

func (c *Client) pinNeoForge(ctx context.Context, game string) (build, error) {
	builds, err := c.neoForgeBuilds(ctx)
	if err != nil {
		return build{}, err
	}
	return c.neoForgeDownload(ctx, builds[game])
}

// exactNeoForge is NeoForge's build id, if it is one for game.
func (c *Client) exactNeoForge(ctx context.Context, game, id string) (build, error) {
	of, beta, ok := neoForgeGame(id)
	if !ok || of != game {
		return build{}, fmt.Errorf("neoforge %q is not for Minecraft %q: %w", id, game, ErrNoBuild)
	}
	b := build{id: id, channel: Stable}
	if beta {
		b.channel = Beta
	}
	return c.neoForgeDownload(ctx, b)
}

// neoForgeDownload is b with the URL and hash of its installer.
func (c *Client) neoForgeDownload(ctx context.Context, b build) (build, error) {
	path := neoForgeDir + b.id + "/" + neoForgeInstaller(b.id)
	b.url = neoForgeMaven + path
	var err error
	b.hash, err = c.sha1(ctx, c.NeoForgeMaven+path)
	return b, err
}

// Where the builds are, both in a maven repository and in the libraries
// directory their installers fill.
const (
	forgeDir    = "/net/minecraftforge/forge/"
	neoForgeDir = "/net/neoforged/neoforge/"
)

func forgeInstaller(game, build string) string {
	return "forge-" + game + "-" + build + "-installer.jar"
}

func neoForgeInstaller(build string) string { return "neoforge-" + build + "-installer.jar" }

// sha1 returns the hash a maven repository publishes next to a file, as
// nodeapi.ParseDownload takes it.
func (c *Client) sha1(ctx context.Context, url string) (string, error) {
	data, err := c.site.Get(ctx, url+".sha1")
	if errors.Is(err, metadata.ErrNotFound) {
		return "", fmt.Errorf("the maven has no such build: %w: %w", ErrNoBuild, err)
	}
	if err != nil {
		return "", err
	}
	return "sha1:" + strings.TrimSpace(string(data)), nil
}
