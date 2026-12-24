package loaders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// release is one Minecraft release in Mojang's manifest.
type release struct {
	ID       string    `json:"id"`
	Type     string    `json:"type"`
	URL      string    `json:"url"` // its version file
	Released time.Time `json:"releaseTime"`
}

// game is what a release's version file says of its server.
type game struct {
	Java struct {
		Major int `json:"majorVersion"`
	} `json:"javaVersion"`
	Downloads struct {
		Server struct {
			SHA1 string `json:"sha1"`
			URL  string `json:"url"`
		} `json:"server"`
	} `json:"downloads"`
}

// parseManifest returns the releases of Mojang's manifest, newest first.
func parseManifest(data []byte) ([]release, error) {
	var manifest struct {
		Versions []release `json:"versions"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("mojang's version manifest: %w", err)
	}
	list := slices.DeleteFunc(manifest.Versions, func(r release) bool {
		return r.Type != "release" || !versionPattern.MatchString(r.ID)
	})
	if len(list) == 0 {
		return nil, errors.New("mojang's version manifest lists no release")
	}
	slices.SortStableFunc(list, func(a, b release) int { return b.Released.Compare(a.Released) })
	return list, nil
}

func parseGame(data []byte) (game, error) {
	var g game
	if err := json.Unmarshal(data, &g); err != nil {
		return game{}, fmt.Errorf("mojang's version file: %w", err)
	}
	return g, nil
}

func (c *Client) releases(ctx context.Context) ([]release, error) {
	return cached(ctx, c, c.Mojang+"/mc/game/version_manifest_v2.json", parseManifest)
}

// release returns the Minecraft release id, or ErrNoBuild.
func (c *Client) release(ctx context.Context, id string) (release, error) {
	list, err := c.releases(ctx)
	if err != nil {
		return release{}, err
	}
	i := slices.IndexFunc(list, func(r release) bool { return r.ID == id })
	if i < 0 {
		return release{}, fmt.Errorf("minecraft %q: %w", id, ErrNoBuild)
	}
	return list[i], nil
}

func (c *Client) game(ctx context.Context, id string) (game, error) {
	r, err := c.release(ctx, id)
	if err != nil {
		return game{}, err
	}
	if !strings.HasPrefix(r.URL, c.Mojang+"/") {
		return game{}, errors.New("mojang's manifest links to another host")
	}
	return cached(ctx, c, r.URL, parseGame)
}

// Java returns the major Java version the Minecraft release id needs, or 0
// if Mojang does not say.
func (c *Client) Java(ctx context.Context, id string) (int, error) {
	g, err := c.game(ctx, id)
	return g.Java.Major, err
}

func (c *Client) pinVanilla(ctx context.Context, id string) (build, error) {
	g, err := c.game(ctx, id)
	if err != nil {
		return build{}, err
	}
	server := g.Downloads.Server
	if server.URL == "" {
		return build{}, ErrNoBuild
	}
	// Up to 1.8.9 the metadata names the old host. The current one has the
	// same files under the same paths.
	url := strings.Replace(server.URL, "https://launcher.mojang.com/", "https://piston-data.mojang.com/", 1)
	return build{channel: Stable, url: url, hash: "sha1:" + server.SHA1}, nil
}

// exactVanilla is pinVanilla for a pack, which names no build of Vanilla.
func (c *Client) exactVanilla(ctx context.Context, game, id string) (build, error) {
	if id != "" {
		return build{}, ErrNoBuild
	}
	return c.pinVanilla(ctx, game)
}
