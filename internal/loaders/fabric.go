package loaders

import (
	"context"
	"encoding/json"
	"fmt"
)

// parseFabric returns the stable versions of one of Fabric's lists (games,
// loaders or installers), in its order, which is newest first.
func parseFabric(data []byte) ([]string, error) {
	var list []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("fabric's versions: %w", err)
	}
	var stable []string
	for _, v := range list {
		if v.Stable && versionPattern.MatchString(v.Version) {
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
	loader, err := c.latestFabric(ctx, "loader")
	if err != nil {
		return build{}, err
	}
	installer, err := c.latestFabric(ctx, "installer")
	if err != nil {
		return build{}, err
	}
	return build{id: loader + "+" + installer, channel: Stable, url: fmt.Sprintf(fabricJar, game, loader, installer)}, nil
}
