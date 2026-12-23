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
)

// Where Forge and NeoForge publish their installers.
const (
	forgeMaven    = "https://maven.minecraftforge.net"
	neoForgeMaven = "https://maven.neoforged.net/releases"
)

// parseForge returns the build of Forge to install for each Minecraft
// version it has: the recommended one, else the latest.
func parseForge(data []byte) (map[string]string, error) {
	var promotions struct {
		Promos map[string]string `json:"promos"` // by <game>-latest and <game>-recommended
	}
	if err := json.Unmarshal(data, &promotions); err != nil {
		return nil, fmt.Errorf("forge's promotions: %w", err)
	}
	builds := map[string]string{}
	for _, kind := range []string{"-latest", "-recommended"} {
		for name, build := range promotions.Promos {
			game, ok := strings.CutSuffix(name, kind)
			if ok && versionPattern.MatchString(game) && versionPattern.MatchString(build) {
				builds[game] = build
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
func parseNeoForge(data []byte) (map[string]string, error) {
	var metadata struct {
		Versions []string `xml:"versioning>versions>version"`
	}
	if err := xml.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("neoforge's versions: %w", err)
	}
	stable, betas := map[string]string{}, map[string]string{}
	for _, build := range metadata.Versions {
		game, beta, ok := neoForgeGame(build)
		if !ok {
			continue
		}
		latest := stable
		if beta {
			latest = betas
		}
		if compareBuilds(build, latest[game]) > 0 {
			latest[game] = build
		}
	}
	maps.Copy(betas, stable)
	if len(betas) == 0 {
		return nil, errors.New("neoforge lists no build")
	}
	return betas, nil
}

func (c *Client) forgeBuilds(ctx context.Context) (map[string]string, error) {
	return cached(ctx, c, c.ForgeFiles+"/net/minecraftforge/forge/promotions_slim.json", parseForge)
}

func (c *Client) neoForgeBuilds(ctx context.Context) (map[string]string, error) {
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

func (c *Client) pinForge(ctx context.Context, game string) (build, url, hash string, err error) {
	builds, err := c.forgeBuilds(ctx)
	if err != nil {
		return "", "", "", err
	}
	build = builds[game]
	path := forgeDir + game + "-" + build + "/" + forgeInstaller(game, build)
	hash, err = c.sha1(ctx, c.ForgeMaven+path)
	return build, forgeMaven + path, hash, err
}

func (c *Client) pinNeoForge(ctx context.Context, game string) (build, url, hash string, err error) {
	builds, err := c.neoForgeBuilds(ctx)
	if err != nil {
		return "", "", "", err
	}
	build = builds[game]
	path := neoForgeDir + build + "/" + neoForgeInstaller(build)
	hash, err = c.sha1(ctx, c.NeoForgeMaven+path)
	return build, neoForgeMaven + path, hash, err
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
	if err != nil {
		return "", err
	}
	return "sha1:" + strings.TrimSpace(string(data)), nil
}
