package loaders

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// paperBuild is one build of Paper for a Minecraft version.
type paperBuild struct {
	ID        int    `json:"id"`
	Channel   string `json:"channel"`
	Downloads struct {
		Server struct {
			Checksums struct {
				SHA256 string `json:"sha256"`
			} `json:"checksums"`
			URL string `json:"url"`
		} `json:"server:default"`
	} `json:"downloads"`
}

// parsePaperGames returns the Minecraft versions Paper has builds for, in no
// order. They include release candidates.
func parsePaperGames(data []byte) ([]string, error) {
	var project struct {
		Versions map[string][]string `json:"versions"` // by major version
	}
	if err := json.Unmarshal(data, &project); err != nil {
		return nil, fmt.Errorf("paper's versions: %w", err)
	}
	var list []string
	for _, games := range project.Versions {
		list = append(list, games...)
	}
	if len(list) == 0 {
		return nil, errors.New("paper lists no version")
	}
	return list, nil
}

// parsePaperBuilds returns the latest stable build of a list, or ErrNoBuild.
func parsePaperBuilds(data []byte) (paperBuild, error) {
	var list []paperBuild
	if err := json.Unmarshal(data, &list); err != nil {
		return paperBuild{}, fmt.Errorf("paper's builds: %w", err)
	}
	list = slices.DeleteFunc(list, func(b paperBuild) bool { return b.Channel != "STABLE" })
	if len(list) == 0 {
		return paperBuild{}, ErrNoBuild
	}
	return slices.MaxFunc(list, func(a, b paperBuild) int { return cmp.Compare(a.ID, b.ID) }), nil
}

func (c *Client) paperGames(ctx context.Context) ([]string, error) {
	return cached(ctx, c, c.Paper+"/v3/projects/paper", parsePaperGames)
}

func (c *Client) pinPaper(ctx context.Context, game string) (build, url, hash string, err error) {
	data, err := c.site.Get(ctx, c.Paper+"/v3/projects/paper/versions/"+game+"/builds")
	if err != nil {
		return "", "", "", err
	}
	b, err := parsePaperBuilds(data)
	if err != nil {
		return "", "", "", err
	}
	server := b.Downloads.Server
	return strconv.Itoa(b.ID), server.URL, "sha256:" + server.Checksums.SHA256, nil
}
