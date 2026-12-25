package loaders

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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

// fabricVersions returns the versions of what, loader or installer, newest
// first.
func (c *Client) fabricVersions(ctx context.Context, what string) ([]fabricVersion, error) {
	data, err := c.site.Get(ctx, c.Fabric+"/v2/versions/"+what)
	if err != nil {
		return nil, err
	}
	list, err := parseFabricList(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return list, nil
}

// fabricJar is where Fabric serves its server jars. Fabric builds each on
// request and publishes no hash for it.
const fabricJar = "https://meta.fabricmc.net/v2/versions/loader/%s/%s/%s/server/jar"

func (c *Client) pinFabric(ctx context.Context, game string) (build, error) {
	return c.fabricBuild(ctx, game, "")
}

func (c *Client) exactFabric(ctx context.Context, game, id string) (build, error) {
	if id == "" || strings.HasSuffix(id, "+") {
		return build{}, ErrNoBuild
	}
	return c.fabricBuild(ctx, game, id)
}

// fabricBuild is the server jar of the loader and the installer in id, as
// Pinned.Build has them. The latest stable one stands in for either that id
// does not name.
func (c *Client) fabricBuild(ctx context.Context, game, id string) (build, error) {
	loaders, err := c.fabricVersions(ctx, "loader")
	if err != nil {
		return build{}, err
	}
	installers, err := c.fabricVersions(ctx, "installer")
	if err != nil {
		return build{}, err
	}
	installer := ""
	if i := strings.LastIndex(id, "+"); i >= 0 && findFabric(loaders, id) < 0 { // old loaders have a + of their own
		id, installer = id[:i], id[i+1:]
	}
	l, i := findFabric(loaders, id), findFabric(installers, installer)
	if l < 0 || i < 0 {
		return build{}, fmt.Errorf("fabric has no such loader or installer: %w", ErrNoBuild)
	}
	// Fabric marks only its latest finished loader: the ones before it were
	// marked in their day, and the ones after it are not finished.
	b := build{id: loaders[l].Version + "+" + installers[i].Version, channel: Beta}
	if findFabric(loaders[:l+1], "") >= 0 {
		b.channel = Stable
	}
	b.url = fmt.Sprintf(fabricJar, game, loaders[l].Version, installers[i].Version)
	return b, nil
}

// findFabric is where list has version, or with "" the latest stable one; -1
// if it is not there.
func findFabric(list []fabricVersion, version string) int {
	return slices.IndexFunc(list, func(v fabricVersion) bool {
		return v.Version == version || version == "" && v.Stable
	})
}
