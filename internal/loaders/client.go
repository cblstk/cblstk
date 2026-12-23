package loaders

import (
	"context"
	"regexp"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
)

const cacheFor = time.Hour

// versionPattern is what a version or a build looks like. Both end up in
// URLs and file names, so nothing else gets past a parser.
var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)

// Client reads the loaders' metadata, and keeps the lists of versions for an
// hour. Its fields are the base URLs of the sources, which tests replace.
type Client struct {
	Mojang        string
	Fabric        string
	Paper         string
	ForgeFiles    string // which builds there are
	ForgeMaven    string
	NeoForgeMaven string

	site metadata.Client
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]page // by URL
}

// page is a response that parsed, and when it was read.
type page struct {
	body []byte
	at   time.Time
}

// NewClient returns a client of the real sources.
func NewClient() *Client {
	return &Client{
		Mojang:        "https://piston-meta.mojang.com",
		Fabric:        "https://meta.fabricmc.net",
		Paper:         "https://fill.papermc.io",
		ForgeFiles:    "https://files.minecraftforge.net",
		ForgeMaven:    forgeMaven,
		NeoForgeMaven: neoForgeMaven,
		now:           time.Now,
		cache:         map[string]page{},
	}
}

// cached parses url's body, from the last hour if it was read then. Only a
// body that parses is kept, so a source that recovers is seen at once.
func cached[T any](ctx context.Context, c *Client, url string, parse func([]byte) (T, error)) (T, error) {
	c.mu.Lock()
	hit, ok := c.cache[url]
	c.mu.Unlock()
	if ok && c.now().Sub(hit.at) < cacheFor {
		return parse(hit.body)
	}
	var none T
	body, err := c.site.Get(ctx, url)
	if err != nil {
		return none, err
	}
	v, err := parse(body)
	if err != nil {
		return none, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[url] = page{body: body, at: c.now()}
	return v, nil
}
