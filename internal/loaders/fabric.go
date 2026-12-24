package loaders

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// fabricVersion is one entry of Fabric's lists of games, loaders and
// installers.
type fabricVersion struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

// parseFabricList returns the versions of one of Fabric's lists that look
// like versions, in its order, which is newest first.
func parseFabricList(data []byte) ([]fabricVersion, error) {
	var list []fabricVersion
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("fabric's versions: %w", err)
	}
	return slices.DeleteFunc(list, func(v fabricVersion) bool { return !versionPattern.MatchString(v.Version) }), nil
}

// parseFabric returns the stable versions of one of Fabric's lists, in its
// order.
func parseFabric(data []byte) ([]string, error) {
	list, err := parseFabricList(data)
	if err != nil {
		return nil, err
	}
	var stable []string
	for _, v := range list {
		if v.Stable {
			stable = append(stable, v.Version)
		}
	}
	if len(stable) == 0 {
		return nil, fmt.Errorf("fabric lists no stable version: %w", ErrNoBuild)
	}
	return stable, nil
}

func (c *Client) fabricGames(ctx context.Context) ([]string, error) {
	return cached(ctx, c, c.Fabric+"/v2/versions/game", parseFabric)
}

// latestFabric returns the latest stable version of what: loader or
// installer.
func (c *Client) latestFabric(ctx context.Context, what string) (string, error) {
	data, err := c.site.Get(ctx, c.Fabric+"/v2/versions/"+what)
	if err != nil {
		return "", err
	}
	list, err := parseFabric(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return list[0], nil
}

// fabricJar is where Fabric serves its server jars. Fabric builds each on
// request and publishes no hash for it.
const fabricJar = "https://meta.fabricmc.net/v2/versions/loader/%s/%s/%s/server/jar"

func (c *Client) pinFabric(ctx context.Context, game string) (build, error) {
	return c.fabricBuild(ctx, game, func(list []fabricVersion) int {
		return slices.IndexFunc(list, func(v fabricVersion) bool { return v.Stable })
	})
}

func (c *Client) exactFabric(ctx context.Context, game, id string) (build, error) {
	return c.fabricBuild(ctx, game, func(list []fabricVersion) int {
		return slices.IndexFunc(list, func(v fabricVersion) bool { return v.Version == id })
	})
}

// fabricBuild is the server jar for game of the loader that pick finds in
// Fabric's list of loaders, with the latest stable installer. pick returns
// -1 if the list has no such loader.
func (c *Client) fabricBuild(ctx context.Context, game string, pick func([]fabricVersion) int) (build, error) {
	data, err := c.site.Get(ctx, c.Fabric+"/v2/versions/loader")
	if err != nil {
		return build{}, err
	}
	loaders, err := parseFabricList(data)
	if err != nil {
		return build{}, fmt.Errorf("loader: %w", err)
	}
	i := pick(loaders)
	if i < 0 {
		return build{}, fmt.Errorf("fabric has no such loader: %w", ErrNoBuild)
	}
	installer, err := c.latestFabric(ctx, "installer")
	if err != nil {
		return build{}, err
	}
	// Fabric marks only its latest finished loader: the ones before it were
	// marked in their day, and the ones after it are not finished.
	loader, channel := loaders[i].Version, Beta
	if slices.ContainsFunc(loaders[:i+1], func(v fabricVersion) bool { return v.Stable }) {
		channel = Stable
	}
	return build{id: loader + "+" + installer, channel: channel, url: fmt.Sprintf(fabricJar, game, loader, installer)}, nil
}
