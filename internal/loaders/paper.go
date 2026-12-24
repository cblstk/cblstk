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

// paperChannels are the channels Paper gives its builds, most finished first.
var paperChannels = []struct {
	names []string
	is    Channel
}{
	{names: []string{"RECOMMENDED", "STABLE"}, is: Stable},
	{names: []string{"BETA"}, is: Beta},
	{names: []string{"ALPHA"}, is: Alpha},
}

// parsePaperBuilds returns the latest build of the most finished channel that
// a list has any in, or ErrNoBuild.
func parsePaperBuilds(data []byte) (build, error) {
	var list []paperBuild
	if err := json.Unmarshal(data, &list); err != nil {
		return build{}, fmt.Errorf("paper's builds: %w", err)
	}
	for _, channel := range paperChannels {
		in := slices.DeleteFunc(slices.Clone(list), func(b paperBuild) bool { return !slices.Contains(channel.names, b.Channel) })
		if len(in) == 0 {
			continue
		}
		latest := slices.MaxFunc(in, func(a, b paperBuild) int { return cmp.Compare(a.ID, b.ID) })
		server := latest.Downloads.Server
		return build{id: strconv.Itoa(latest.ID), channel: channel.is, url: server.URL, hash: "sha256:" + server.Checksums.SHA256}, nil
	}
	return build{}, ErrNoBuild
}

func (c *Client) paperGames(ctx context.Context) ([]string, error) {
	return cached(ctx, c, c.Paper+"/v3/projects/paper", parsePaperGames)
}

func (c *Client) pinPaper(ctx context.Context, game string) (build, error) {
	data, err := c.site.Get(ctx, c.Paper+"/v3/projects/paper/versions/"+game+"/builds")
	if err != nil {
		return build{}, err
	}
	return parsePaperBuilds(data)
}
