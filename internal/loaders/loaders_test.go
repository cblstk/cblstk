package loaders

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const mojangMeta = "https://piston-meta.mojang.com"

// sources stands in for the loaders' metadata servers: each path answers
// with a file of testdata, trimmed from the real response, or with a body
// set by the test.
type sources struct {
	mu     sync.Mutex
	files  map[string]string // path to file in testdata
	bodies map[string]string // path to body, before files
	hits   map[string]int
}

func (s *sources) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits[r.URL.Path]++
	body, ok := s.bodies[r.URL.Path]
	if file, known := s.files[r.URL.Path]; !ok && known {
		data, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		body, ok = string(data), true
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	// The manifest links to version files by absolute URL.
	_, _ = w.Write([]byte(strings.ReplaceAll(body, mojangMeta, "http://"+r.Host+"/mojang")))
}

// set answers path with body from now on.
func (s *sources) set(path, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies[path] = body
}

func (s *sources) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

const neoForgeMetadata = "/neoforge/net/neoforged/neoforge/maven-metadata.xml"

const manifestPath = "/mojang/mc/game/version_manifest_v2.json"

func newTestClient(t *testing.T) (*Client, *sources) {
	t.Helper()
	s := &sources{hits: map[string]int{}, bodies: map[string]string{}, files: map[string]string{
		manifestPath: "mojang-manifest.json",
		"/mojang/v1/packages/2e78ccd27d8b41f8450ba452a9d47689ee544578/26.4.1.json": "mojang-26.4.1.json",
		"/fabric/v2/versions/game":                                   "fabric-game.json",
		"/fabric/v2/versions/loader":                                 "fabric-loader.json",
		"/fabric/v2/versions/installer":                              "fabric-installer.json",
		"/paper/v3/projects/paper":                                   "paper-project.json",
		"/paper/v3/projects/paper/versions/26.2/builds":              "paper-26.2.json",
		"/paper/v3/projects/paper/versions/26.4/builds":              "paper-26.4.json",
		"/forge-files/net/minecraftforge/forge/promotions_slim.json": "forge-promotions.json",
		neoForgeMetadata:                                             "neoforge-metadata.xml",
	}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	const sha1 = "473876c63f20d393713af37090362e9f3a438e2b"
	for _, jar := range []string{
		"/forge/net/minecraftforge/forge/26.4.1-68.0.1/forge-26.4.1-68.0.1-installer.jar",
		"/forge/net/minecraftforge/forge/26.3-66.1.13/forge-26.3-66.1.13-installer.jar",
		"/neoforge/net/neoforged/neoforge/26.4.1.5-beta/neoforge-26.4.1.5-beta-installer.jar",
		"/neoforge/net/neoforged/neoforge/26.3.0.119/neoforge-26.3.0.119-installer.jar",
		"/neoforge/net/neoforged/neoforge/21.1.268/neoforge-21.1.268-installer.jar",
	} {
		s.bodies[jar+".sha1"] = sha1 + "\n"
	}
	c := NewClient()
	c.Mojang, c.Fabric, c.Paper = srv.URL+"/mojang", srv.URL+"/fabric", srv.URL+"/paper"
	c.ForgeFiles, c.ForgeMaven, c.NeoForgeMaven = srv.URL+"/forge-files", srv.URL+"/forge", srv.URL+"/neoforge"
	return c, s
}

func TestParseLoader(t *testing.T) {
	for _, l := range All() {
		if got, err := ParseLoader(string(l)); err != nil || got != l {
			t.Errorf("ParseLoader(%q) = %q, %v", l, got, err)
		}
	}
	for _, bad := range []string{"", "Vanilla", "quilt"} {
		if got, err := ParseLoader(bad); !errors.Is(err, ErrUnknownLoader) || got != "" {
			t.Errorf("ParseLoader(%q) = %q, %v; want ErrUnknownLoader", bad, got, err)
		}
	}
}

func TestVersions(t *testing.T) {
	tests := []struct {
		give Loader
		want string // newest first
	}{
		// From 1.2.5, the first with a server jar in the metadata; no snapshots.
		{give: Vanilla, want: "26.4.1 26.4 26.3 26.2 26.1.2 26.1 1.21.11 1.21.1 1.21 1.20.2 1.20.1 1.17 1.16.5 1.14 1.13.2 1.2.5"},
		{give: Fabric, want: "26.4.1 26.4 26.3 26.2 26.1.2 26.1 1.21.11 1.21.1 1.21 1.20.2 1.20.1 1.17 1.16.5 1.14"},
		// Paper skipped 26.1, and has no release candidates here.
		{give: Paper, want: "26.4.1 26.4 26.3 26.2 26.1.2 1.21.11 1.21.1 1.21 1.20.2 1.20.1 1.17 1.16.5 1.14 1.13.2"},
		// From 1.17, the first with an args file, though Forge has older ones.
		{give: Forge, want: "26.4.1 26.4 26.3 26.2 1.21.11 1.21.1 1.20.1"},
		// Not 26.1, which has only an alpha for a snapshot here.
		{give: NeoForge, want: "26.4.1 26.4 26.3 26.1.2 1.21.11 1.21.1 1.21 1.20.2"},
	}
	for _, tt := range tests {
		t.Run(string(tt.give), func(t *testing.T) {
			c, _ := newTestClient(t)
			got, err := c.Versions(t.Context(), tt.give)
			if err != nil || strings.Join(got, " ") != tt.want {
				t.Errorf("Versions = %v, %v; want %s", got, err, tt.want)
			}
		})
	}
}

func TestVersionsNeverEmpty(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "not JSON", body: "<html>down for maintenance</html>"},
		{name: "no versions", body: `{"versions": []}`},
		{name: "only snapshots", body: `{"versions": [{"id": "27w01a", "type": "snapshot"}]}`},
		{name: "too big", body: `{"versions": []}` + strings.Repeat(" ", maxMetadata)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, s := newTestClient(t)
			s.set(manifestPath, tt.body)
			if got, err := c.Versions(t.Context(), Vanilla); err == nil || got != nil {
				t.Errorf("Versions = %v, %v; want an error", got, err)
			}
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		c, _ := newTestClient(t)
		c.Mojang = "http://127.0.0.1:1"
		if got, err := c.Versions(t.Context(), Vanilla); err == nil {
			t.Errorf("Versions = %v, want an error", got)
		}
	})
	t.Run("not found", func(t *testing.T) {
		c, _ := newTestClient(t)
		c.Mojang += "/nothing-here"
		if _, err := c.Versions(t.Context(), Vanilla); err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("Versions: %v, want an error with the status", err)
		}
	})
}

func TestVersionsAreCachedForAnHour(t *testing.T) {
	c, s := newTestClient(t)
	now := time.Now()
	c.now = func() time.Time { return now }
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {59 * time.Minute, 1}, {time.Minute, 2}} {
		now = now.Add(step.after)
		if _, err := c.Versions(t.Context(), Vanilla); err != nil {
			t.Fatal(err)
		}
		if got := s.count(manifestPath); got != step.want {
			t.Errorf("%s later: %d requests, want %d", step.after, got, step.want)
		}
	}
	// A failure is not remembered.
	s.set(manifestPath, "oops")
	now = now.Add(time.Hour)
	if _, err := c.Versions(t.Context(), Vanilla); err == nil {
		t.Fatal("a broken manifest was accepted")
	}
	s.set(manifestPath, `{"versions": [{"id": "27.1", "type": "release", "releaseTime": "2027-03-01T00:00:00Z"}, {"id": "1.2.5", "type": "release", "releaseTime": "2012-03-01T00:00:00Z"}]}`)
	if got, err := c.Versions(t.Context(), Vanilla); err != nil || !slices.Equal(got, []string{"27.1", "1.2.5"}) {
		t.Errorf("Versions after the source recovered = %v, %v", got, err)
	}
}

const installerSHA1 = "sha1:473876c63f20d393713af37090362e9f3a438e2b"

func TestResolve(t *testing.T) {
	tests := []struct {
		name       string
		giveLoader Loader
		giveGame   string
		wantBuild  string
		wantURL    string
		wantFile   string
		wantHash   string
		wantArgs   string
	}{
		{
			name: "vanilla", giveLoader: Vanilla, giveGame: "26.4.1",
			wantURL:  "https://piston-data.mojang.com/v1/objects/20079a472e74225dc17f924ae69eb7710b372f58/server.jar",
			wantFile: "minecraft-server-26.4.1.jar", wantHash: "sha1:20079a472e74225dc17f924ae69eb7710b372f58",
		},
		{
			// Not 0.21.0, which is newer but not stable.
			name: "fabric", giveLoader: Fabric, giveGame: "26.4", wantBuild: "0.20.1+2.0.1",
			wantURL:  "https://meta.fabricmc.net/v2/versions/loader/26.4/0.20.1/2.0.1/server/jar",
			wantFile: "fabric-server-26.4-0.20.1+2.0.1.jar",
		},
		{
			name: "paper", giveLoader: Paper, giveGame: "26.2", wantBuild: "135",
			wantURL:  "https://fill-data.papermc.io/v1/objects/ef3dbc68b013deafdbbee3bebf1ba351671ebcda94a8f136809b7532d5ba2fe1/paper-26.2-135.jar",
			wantFile: "paper-26.2-135.jar", wantHash: "sha256:ef3dbc68b013deafdbbee3bebf1ba351671ebcda94a8f136809b7532d5ba2fe1",
		},
		{
			name: "forge, recommended", giveLoader: Forge, giveGame: "26.3", wantBuild: "66.1.13",
			wantURL:  "https://maven.minecraftforge.net/net/minecraftforge/forge/26.3-66.1.13/forge-26.3-66.1.13-installer.jar",
			wantFile: "forge-26.3-66.1.13-installer.jar", wantHash: installerSHA1,
			wantArgs: "libraries/net/minecraftforge/forge/26.3-66.1.13/unix_args.txt",
		},
		{
			name: "forge, none recommended", giveLoader: Forge, giveGame: "26.4.1", wantBuild: "68.0.1",
			wantURL:  "https://maven.minecraftforge.net/net/minecraftforge/forge/26.4.1-68.0.1/forge-26.4.1-68.0.1-installer.jar",
			wantFile: "forge-26.4.1-68.0.1-installer.jar", wantHash: installerSHA1,
			wantArgs: "libraries/net/minecraftforge/forge/26.4.1-68.0.1/unix_args.txt",
		},
		{
			name: "neoforge", giveLoader: NeoForge, giveGame: "26.3", wantBuild: "26.3.0.119",
			wantURL:  "https://maven.neoforged.net/releases/net/neoforged/neoforge/26.3.0.119/neoforge-26.3.0.119-installer.jar",
			wantFile: "neoforge-26.3.0.119-installer.jar", wantHash: installerSHA1,
			wantArgs: "libraries/net/neoforged/neoforge/26.3.0.119/unix_args.txt",
		},
		{
			name: "neoforge for a 1.x version", giveLoader: NeoForge, giveGame: "1.21.1", wantBuild: "21.1.268",
			wantURL:  "https://maven.neoforged.net/releases/net/neoforged/neoforge/21.1.268/neoforge-21.1.268-installer.jar",
			wantFile: "neoforge-21.1.268-installer.jar", wantHash: installerSHA1,
			wantArgs: "libraries/net/neoforged/neoforge/21.1.268/unix_args.txt",
		},
		{
			name: "neoforge with only betas", giveLoader: NeoForge, giveGame: "26.4.1", wantBuild: "26.4.1.5-beta",
			wantURL:  "https://maven.neoforged.net/releases/net/neoforged/neoforge/26.4.1.5-beta/neoforge-26.4.1.5-beta-installer.jar",
			wantFile: "neoforge-26.4.1.5-beta-installer.jar", wantHash: installerSHA1,
			wantArgs: "libraries/net/neoforged/neoforge/26.4.1.5-beta/unix_args.txt",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newTestClient(t)
			p, d, err := c.Resolve(t.Context(), tt.giveLoader, tt.giveGame)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if want := (Pinned{Loader: tt.giveLoader, Game: tt.giveGame, Build: tt.wantBuild}); p != want {
				t.Errorf("pinned %+v, want %+v", p, want)
			}
			if d.URL() != tt.wantURL || d.File() != tt.wantFile || d.Hash() != tt.wantHash {
				t.Errorf("download = %s as %s, hash %q; want %s as %s, hash %q", d.URL(), d.File(), d.Hash(), tt.wantURL, tt.wantFile, tt.wantHash)
			}
			if jar, args := p.Files(); jar != tt.wantFile || args != tt.wantArgs {
				t.Errorf("Files = %q, %q; want %q, %q", jar, args, tt.wantFile, tt.wantArgs)
			}
		})
	}
}

func TestResolveRefuses(t *testing.T) {
	const version = "/mojang/v1/packages/2e78ccd27d8b41f8450ba452a9d47689ee544578/26.4.1.json"
	tests := []struct {
		name       string
		giveLoader Loader
		giveGame   string
		path, body string // what a source answers, if not its file
		wantErr    error  // nil means any
	}{
		{name: "a snapshot", giveLoader: Vanilla, giveGame: "26.4.1-rc-4", wantErr: ErrNoBuild},
		{name: "a version from before server jars", giveLoader: Vanilla, giveGame: "1.2.4", wantErr: ErrNoBuild},
		{name: "a version fabric lacks", giveLoader: Fabric, giveGame: "1.13.2", wantErr: ErrNoBuild},
		{name: "a made-up version", giveLoader: Fabric, giveGame: "../../x", wantErr: ErrNoBuild},
		{name: "an unknown loader", giveLoader: "quilt", giveGame: "26.4", wantErr: ErrUnknownLoader},
		{name: "a version without a server jar", giveLoader: Vanilla, giveGame: "26.4.1", path: version, body: `{"downloads": {}}`, wantErr: ErrNoBuild},
		{
			name: "a jar on another host", giveLoader: Vanilla, giveGame: "26.4.1", path: version,
			body:    `{"downloads": {"server": {"sha1": "20079a472e74225dc17f924ae69eb7710b372f58", "url": "https://example.com/server.jar"}}}`,
			wantErr: nodeapi.ErrInvalidDownload,
		},
		{
			name: "a jar without a hash", giveLoader: Vanilla, giveGame: "26.4.1", path: version,
			body:    `{"downloads": {"server": {"url": "https://piston-data.mojang.com/server.jar"}}}`,
			wantErr: nodeapi.ErrInvalidDownload,
		},
		{
			name: "a version file on another host", giveLoader: Vanilla, giveGame: "27.1", path: manifestPath,
			body: `{"versions": [{"id": "27.1", "type": "release", "url": "https://example.com/27.1.json"}, {"id": "1.2.5", "type": "release"}]}`,
		},
		{name: "no stable fabric loader", giveLoader: Fabric, giveGame: "26.4", path: "/fabric/v2/versions/loader", body: `[{"version": "0.21.0", "stable": false}]`, wantErr: ErrNoBuild},
		{name: "no stable fabric installer", giveLoader: Fabric, giveGame: "26.4", path: "/fabric/v2/versions/installer", body: `[]`, wantErr: ErrNoBuild},
		{name: "a fabric loader that is no version", giveLoader: Fabric, giveGame: "26.4", path: "/fabric/v2/versions/loader", body: `[{"version": "../x", "stable": true}]`, wantErr: ErrNoBuild},
		{name: "paper with only alpha builds", giveLoader: Paper, giveGame: "26.4", wantErr: ErrNoBuild},
		{name: "a version paper lacks", giveLoader: Paper, giveGame: "26.1", wantErr: ErrNoBuild},
		{name: "a paper build without a jar", giveLoader: Paper, giveGame: "26.2", path: paperBuilds, body: `[{"id": 9, "channel": "STABLE", "downloads": {}}]`, wantErr: nodeapi.ErrInvalidDownload},
		{name: "forge from before the args file", giveLoader: Forge, giveGame: "1.16.5", wantErr: ErrNoBuild},
		{name: "forge without a published hash", giveLoader: Forge, giveGame: "26.4"},
		{name: "forge with a bad hash", giveLoader: Forge, giveGame: "26.3", path: "/forge/net/minecraftforge/forge/26.3-66.1.13/forge-26.3-66.1.13-installer.jar.sha1", body: "<html>", wantErr: nodeapi.ErrInvalidDownload},
		{name: "a neoforge version that is only a snapshot's", giveLoader: NeoForge, giveGame: "26.1", wantErr: ErrNoBuild},
		{name: "neoforge metadata that is no XML", giveLoader: NeoForge, giveGame: "26.3", path: neoForgeMetadata, body: "{}"},
		{name: "paper builds that are no JSON", giveLoader: Paper, giveGame: "26.2", path: paperBuilds, body: `<html>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, s := newTestClient(t)
			if tt.path != "" {
				s.set(tt.path, tt.body)
			}
			p, d, err := c.Resolve(t.Context(), tt.giveLoader, tt.giveGame)
			if err == nil || tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("Resolve: %v, want %v", err, tt.wantErr)
			}
			if p != (Pinned{}) || d != (nodeapi.Download{}) {
				t.Errorf("Resolve returned %+v and %+v with an error", p, d)
			}
		})
	}
}

const paperBuilds = "/paper/v3/projects/paper/versions/26.2/builds"

// TestResolvePaperTakesTheLatestStable gives Paper's builds in no order,
// with a newer build that is not stable.
func TestResolvePaperTakesTheLatestStable(t *testing.T) {
	c, s := newTestClient(t)
	build := func(id, channel string) string {
		return `{"id": ` + id + `, "channel": "` + channel + `", "downloads": {"server:default": {
			"checksums": {"sha256": "` + strings.Repeat("ab", 32) + `"}, "url": "https://fill-data.papermc.io/` + id + `.jar"}}}`
	}
	s.set(paperBuilds, "["+build("9", "STABLE")+","+build("10", "STABLE")+","+build("11", "BETA")+","+build("8", "STABLE")+"]")
	p, d, err := c.Resolve(t.Context(), Paper, "26.2")
	if err != nil || p.Build != "10" || d.URL() != "https://fill-data.papermc.io/10.jar" {
		t.Errorf("Resolve = %+v from %s, %v; want build 10", p, d.URL(), err)
	}
}

// TestResolveForgePrefersRecommended has a newer build that is not the
// recommended one.
func TestResolveForgePrefersRecommended(t *testing.T) {
	c, s := newTestClient(t)
	s.set("/forge-files/net/minecraftforge/forge/promotions_slim.json",
		`{"promos": {"26.3-latest": "66.9.9", "26.3-recommended": "66.1.13"}}`)
	if p, _, err := c.Resolve(t.Context(), Forge, "26.3"); err != nil || p.Build != "66.1.13" {
		t.Errorf("Resolve = %+v, %v; want the recommended 66.1.13", p, err)
	}
}

// TestResolveOldVanilla: up to 1.8.9 Mojang's metadata names its old download
// host, whose files are all on the current one too.
func TestResolveOldVanilla(t *testing.T) {
	c, s := newTestClient(t)
	s.set("/mojang/v1/packages/2e78ccd27d8b41f8450ba452a9d47689ee544578/26.4.1.json", `{"downloads": {"server": {
		"sha1": "d8321edc9470e56b8ad5c67bbd16beba25843336",
		"url": "https://launcher.mojang.com/v1/objects/d8321edc9470e56b8ad5c67bbd16beba25843336/server.jar"}}}`)
	_, d, err := c.Resolve(t.Context(), Vanilla, "26.4.1")
	if want := "https://piston-data.mojang.com/v1/objects/d8321edc9470e56b8ad5c67bbd16beba25843336/server.jar"; err != nil || d.URL() != want {
		t.Errorf("Resolve = %q, %v; want %s", d.URL(), err, want)
	}
}

func TestFilesOfNoLoader(t *testing.T) {
	if jar, args := (Pinned{}).Files(); jar != "" || args != "" {
		t.Errorf("Files of a server with its own jar = %q, %q; want none", jar, args)
	}
}

func TestJava(t *testing.T) {
	c, _ := newTestClient(t)
	if got, err := c.Java(t.Context(), "26.4.1"); err != nil || got != 25 {
		t.Errorf("Java(26.4.1) = %d, %v; want 25", got, err)
	}
	if _, err := c.Java(t.Context(), "9.9"); !errors.Is(err, ErrNoBuild) {
		t.Errorf("Java(9.9): %v, want ErrNoBuild", err)
	}
}

func TestNewer(t *testing.T) {
	tests := []struct {
		name     string
		from, to Pinned
		want     bool
	}{
		{name: "a later game version", from: Pinned{Vanilla, "26.4", ""}, to: Pinned{Vanilla, "26.4.1", ""}, want: true},
		{name: "a later one that sorts lower", from: Pinned{Vanilla, "1.21.11", ""}, to: Pinned{Vanilla, "26.1", ""}, want: true},
		{name: "an earlier game version", from: Pinned{Vanilla, "26.4.1", ""}, to: Pinned{Vanilla, "26.4", ""}},
		{name: "an earlier one with a later build", from: Pinned{Fabric, "26.4", "0.20.0+2.0.1"}, to: Pinned{Fabric, "26.3", "0.20.1+2.0.1"}},
		{name: "a later one with an earlier build", from: Pinned{Fabric, "26.3", "0.20.1+2.0.1"}, to: Pinned{Fabric, "26.4", "0.20.0+2.0.1"}, want: true},
		{name: "the same", from: Pinned{Vanilla, "26.4", ""}, to: Pinned{Vanilla, "26.4", ""}},
		{name: "a later build", from: Pinned{Fabric, "26.4", "0.9.9+2.0.1"}, to: Pinned{Fabric, "26.4", "0.20.1+2.0.1"}, want: true},
		{name: "a later installer", from: Pinned{Fabric, "26.4", "0.20.1+2.0.1"}, to: Pinned{Fabric, "26.4", "0.20.1+2.0.10"}, want: true},
		{name: "an earlier build", from: Pinned{Fabric, "26.4", "0.20.1+2.0.1"}, to: Pinned{Fabric, "26.4", "0.20.0+2.0.1"}},
		{name: "a later paper build", from: Pinned{Paper, "26.2", "99"}, to: Pinned{Paper, "26.2", "135"}, want: true},
		{name: "a later neoforge beta", from: Pinned{NeoForge, "26.4", "26.4.0.9-beta"}, to: Pinned{NeoForge, "26.4", "26.4.0.34-beta"}, want: true},
		{name: "a forge build", from: Pinned{Forge, "1.20.1", "47.4.9"}, to: Pinned{Forge, "1.20.1", "47.4.32"}, want: true},
		{name: "another loader", from: Pinned{Vanilla, "26.3", ""}, to: Pinned{Fabric, "26.4", "0.20.1+2.0.1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newTestClient(t)
			if got, err := c.Newer(t.Context(), tt.from, tt.to); err != nil || got != tt.want {
				t.Errorf("Newer(%v, %v) = %t, %v; want %t", tt.from, tt.to, got, err, tt.want)
			}
		})
	}
	c, _ := newTestClient(t)
	for _, p := range [][2]Pinned{
		{{Vanilla, "26.4", ""}, {Vanilla, "9.9", ""}},
		{{Vanilla, "9.9", ""}, {Vanilla, "26.4", ""}},
	} {
		if got, err := c.Newer(t.Context(), p[0], p[1]); !errors.Is(err, ErrNoBuild) || got {
			t.Errorf("Newer(%v, %v) = %t, %v; want ErrNoBuild", p[0], p[1], got, err)
		}
	}
}

// TestRequestsNameCblstk: Paper asks its API's users to say what they are and
// where to reach them.
func TestRequestsNameCblstk(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.UserAgent() }))
	defer srv.Close()
	c := NewClient()
	c.Mojang = srv.URL
	_, _ = c.Versions(t.Context(), Vanilla) // the empty answer is an error
	if want := "cblstk (https://git.h0stb3rry.org/cblstk/cblstk)"; got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
}

func TestFetchStopsWithItsContext(t *testing.T) {
	c, _ := newTestClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Versions(ctx, Vanilla); !errors.Is(err, context.Canceled) {
		t.Errorf("Versions: %v, want context.Canceled", err)
	}
}

// seed adds the files of testdata that match pattern to a fuzz test.
func seed(f *testing.F, pattern string) {
	f.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", pattern))
	if err != nil || len(files) == 0 {
		f.Fatalf("no seeds for %s: %v", pattern, err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
}

func FuzzParseManifest(f *testing.F) {
	seed(f, "mojang-manifest.json")
	f.Fuzz(func(t *testing.T, data []byte) {
		list, err := parseManifest(data)
		for i, r := range list {
			if err != nil || !versionPattern.MatchString(r.ID) || i > 0 && r.Released.After(list[i-1].Released) {
				t.Errorf("release %d = %+v, %v; want valid ids, newest first", i, r, err)
			}
		}
	})
}

func FuzzParseGame(f *testing.F) {
	seed(f, "mojang-26.4.1.json")
	f.Fuzz(func(t *testing.T, data []byte) {
		if g, err := parseGame(data); err != nil && g != (game{}) {
			t.Errorf("parseGame = %+v with %v", g, err)
		}
	})
}

func FuzzParseFabric(f *testing.F) {
	seed(f, "fabric-*.json")
	f.Fuzz(func(t *testing.T, data []byte) {
		list, err := parseFabric(data)
		for _, v := range list {
			if err != nil || !versionPattern.MatchString(v) {
				t.Errorf("version %q, %v; want only valid versions", v, err)
			}
		}
	})
}

func FuzzParsePaperGames(f *testing.F) {
	seed(f, "paper-project.json")
	f.Fuzz(func(t *testing.T, data []byte) {
		if list, err := parsePaperGames(data); (len(list) == 0) != (err != nil) {
			t.Errorf("parsePaperGames = %v, %v; want versions or an error", list, err)
		}
	})
}

func FuzzParsePaperBuilds(f *testing.F) {
	seed(f, "paper-26*.json")
	f.Fuzz(func(t *testing.T, data []byte) {
		if b, err := parsePaperBuilds(data); err == nil && b.Channel != "STABLE" {
			t.Errorf("parsePaperBuilds = %+v, want a stable build or an error", b)
		}
	})
}

func FuzzParseForge(f *testing.F) {
	seed(f, "forge-promotions.json")
	f.Fuzz(func(t *testing.T, data []byte) {
		builds, err := parseForge(data)
		if (len(builds) == 0) != (err != nil) {
			t.Errorf("parseForge = %v, %v; want builds or an error", builds, err)
		}
		for game, build := range builds {
			if !versionPattern.MatchString(game) || !versionPattern.MatchString(build) {
				t.Errorf("build %q for %q, want only valid versions", build, game)
			}
		}
	})
}

func FuzzParseNeoForge(f *testing.F) {
	seed(f, "neoforge-metadata.xml")
	f.Fuzz(func(t *testing.T, data []byte) {
		builds, err := parseNeoForge(data)
		if (len(builds) == 0) != (err != nil) {
			t.Errorf("parseNeoForge = %v, %v; want builds or an error", builds, err)
		}
		for game, build := range builds {
			if !versionPattern.MatchString(game) || !versionPattern.MatchString(build) {
				t.Errorf("build %q for %q, want only valid versions", build, game)
			}
		}
	})
}

func TestPinnedString(t *testing.T) {
	tests := []struct {
		give Pinned
		want string
	}{
		{give: Pinned{Loader: Paper, Game: "26.2", Build: "123"}, want: "paper 26.2 123"},
		{give: Pinned{Loader: Vanilla, Game: "26.4.1"}, want: "vanilla 26.4.1"},
		{give: Pinned{}, want: ""},
	}
	for _, tt := range tests {
		if got := tt.give.String(); got != tt.want {
			t.Errorf("%#v.String() = %q, want %q", tt.give, got, tt.want)
		}
	}
}

// TestMetadataStaysOnHTTPS checks that no redirect leads a source's metadata,
// with the hashes in it, onto plain http.
func TestMetadataStaysOnHTTPS(t *testing.T) {
	manifest, err := os.ReadFile("testdata/mojang-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	serve := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(manifest) })
	plain, secure := httptest.NewServer(serve), httptest.NewTLSServer(serve)
	defer plain.Close()
	defer secure.Close()
	for _, tt := range []struct {
		name, to string
		wantErr  bool
	}{
		{name: "to https", to: secure.URL},
		{name: "to http", to: plain.URL, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source := httptest.NewTLSServer(http.RedirectHandler(tt.to, http.StatusFound))
			defer source.Close()
			c := NewClient()
			c.Mojang, c.http.Transport = source.URL, source.Client().Transport // it trusts every httptest server
			if _, err := c.Versions(t.Context(), Vanilla); (err != nil) != tt.wantErr {
				t.Errorf("Versions = %v, want an error: %v", err, tt.wantErr)
			}
		})
	}
}

func TestMetadataRedirectsEnd(t *testing.T) {
	via := func(n int) []*http.Request {
		return slices.Repeat([]*http.Request{httptest.NewRequest(http.MethodGet, "https://a.example/", nil)}, n)
	}
	if err := checkRedirect(via(1)[0], via(maxRedirects)); err != nil {
		t.Errorf("redirect %d = %v, want it followed", maxRedirects, err)
	}
	if err := checkRedirect(via(1)[0], via(maxRedirects+1)); err == nil {
		t.Errorf("redirect %d is followed, want an error", maxRedirects+1)
	}
}

func TestParseForge(t *testing.T) {
	got, err := parseForge([]byte(`{"promos": {"27.1-latest": "70.0.1", "../x-latest": "1.0", "26.4-latest": "../x", "26.3": "66.0"}}`))
	if want := map[string]string{"27.1": "70.0.1"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("parseForge = %v, %v; want %v: nothing that is no version", got, err, want)
	}
}

func TestParseNeoForge(t *testing.T) {
	metadata := func(builds ...string) []byte {
		return []byte("<metadata><versioning><versions><version>" + strings.Join(builds, "</version><version>") + "</version></versions></versioning></metadata>")
	}
	for _, tt := range []struct {
		name string
		give []byte
		want map[string]string
	}{
		{name: "one build", give: metadata("26.4.1.5-beta"), want: map[string]string{"26.4.1": "26.4.1.5-beta"}},
		{name: "the first of two alike", give: metadata("26.3.0.5", "26.3.0.05"), want: map[string]string{"26.3": "26.3.0.5"}},
		{name: "not a snapshot's", give: metadata("26.3.0.5", "0.27w01a.1"), want: map[string]string{"26.3": "26.3.0.5"}},
	} {
		if got, err := parseNeoForge(tt.give); err != nil || !maps.Equal(got, tt.want) {
			t.Errorf("%s: parseNeoForge = %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
	if game, beta, ok := neoForgeGame("0.27w01a.1"); game != "" || beta || ok {
		t.Errorf("a snapshot's build is for %q, beta %v, %v; want nothing", game, beta, ok)
	}
}

// TestParseOne checks that a source with a single entry has one.
func TestParseOne(t *testing.T) {
	if got, err := parseManifest([]byte(`{"versions": [{"id": "27.1", "type": "release"}]}`)); err != nil || len(got) != 1 {
		t.Errorf("parseManifest = %v, %v; want one release", got, err)
	}
	if got, err := parsePaperGames([]byte(`{"versions": {"27": ["27.1"]}}`)); err != nil || len(got) != 1 {
		t.Errorf("parsePaperGames = %v, %v; want one version", got, err)
	}
}

func TestMetadataSizeLimit(t *testing.T) {
	const list = `{"versions": [{"id": "27.1", "type": "release"}]}`
	for name, tt := range map[string]struct {
		size    int
		wantErr bool
	}{
		"as big as allowed": {size: maxMetadata},
		"a byte more":       {size: maxMetadata + 1, wantErr: true},
	} {
		c, s := newTestClient(t)
		s.set(manifestPath, list+strings.Repeat(" ", tt.size-len(list)))
		if _, err := c.releases(t.Context()); (err != nil) != tt.wantErr {
			t.Errorf("%s: %v, want an error: %v", name, err, tt.wantErr)
		}
	}
}

func TestIsJar(t *testing.T) {
	builds := map[Loader]string{Vanilla: "", Fabric: "0.20.1+2.0.1", Paper: "71", Forge: "61.0.3", NeoForge: "26.4.1-beta"}
	for _, l := range All() {
		if jar, _ := (Pinned{Loader: l, Game: "26.4.1", Build: builds[l]}).Files(); !IsJar(jar) {
			t.Errorf("IsJar(%q) = false for what cblstk installs", jar)
		}
	}
	for _, name := range []string{"server.jar", "paper.jar", "paper-plugin.jar", "fabric-api-0.100.0+1.21.jar", "forge-1.21.jar", "minecraft-server-26.4.jar.bak", "my-paper-26.4-71.jar", ""} {
		if IsJar(name) {
			t.Errorf("IsJar(%q) = true for a file of the owner's", name)
		}
	}
}
