package modrinth

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const packURL = "https://cdn.modrinth.com/data/5FFgwNNP/versions/YQpPe5Iu/A%20Pack%20%5BFabric%5D.mrpack"

// cdn has what c reads of Modrinth's files come from h.
func cdn(t *testing.T, c *Client, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c.Files = srv.URL
}

// anArchive is a zip of files, given as name and content in turn.
func anArchive(t testing.TB, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i < len(files); i += 2 {
		f, err := w.Create(files[i])
		if err == nil {
			_, err = f.Write([]byte(files[i+1]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// anIndex is a pack's index with these dependencies and files, in JSON.
func anIndex(dependencies string, files ...string) string {
	return fmt.Sprintf(`{"game": "minecraft", "formatVersion": 1, "versionId": "1", "name": "A pack", "dependencies": {%s}, "files": [%s]}`,
		dependencies, strings.Join(files, ","))
}

var aHash = strings.Repeat("0a", 64)

// packFile is a file of an index, for the side server as env says; "" is
// for a file that doesn't say.
func packFile(path, env, download string, size int64) string {
	if env != "" {
		env = fmt.Sprintf(`"env": {"client": "required", "server": %q},`, env)
	}
	return fmt.Sprintf(`{"path": %q, %s "hashes": {"sha1": "x", "sha512": %q}, "downloads": [%q], "fileSize": %d}`, path, env, aHash, download, size)
}

const (
	onFabric = `"minecraft": "1.21.1", "fabric-loader": "0.20.1"`
	aMod     = "https://cdn.modrinth.com/data/gvQqBUqZ/versions/1/a.jar"
)

// packVersion is a version of a modpack whose archive is at url.
func packVersion(url string, size int64) Version {
	return Version{ID: "YQpPe5Iu", archive: archive{url: url, sha512: aHash, size: size}}
}

func TestPack(t *testing.T) {
	archive := anArchive(t, "overrides/config/big", strings.Repeat("filler", 1000), "modrinth.index.json", testdata(t, "pack-index.json"))
	c, _ := newTestClient(t, nil)
	cdn(t, c, func(w http.ResponseWriter, r *http.Request) {
		if want := "/data/5FFgwNNP/versions/YQpPe5Iu/A Pack [Fabric].mrpack"; r.URL.Path != want {
			t.Errorf("asked for %q, want %q", r.URL.Path, want)
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(archive))
	})
	got, err := c.Pack(t.Context(), packVersion(packURL, int64(len(archive))))
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if got.Loader != loaders.Fabric || got.Game != "1.21.1" || got.Build != "0.20.1" {
		t.Errorf("Pack is for %s %s %s, want fabric 1.21.1 0.20.1", got.Loader, got.Game, got.Build)
	}
	if m := got.Pack; m.URL() != packURL || m.SHA512() != aHash || len(m.Files()) != 2 {
		t.Errorf("a node installs %s, hash %s, and %d files", m.URL(), m.SHA512(), len(m.Files()))
	}
	// particlerain is for players only.
	if want := "mods/Cobblemon-fabric-1.8.0+1.21.1.jar mods/fabric-api-0.116.14+1.21.1.jar"; paths(t, got) != want {
		t.Errorf("files %q, want %q", paths(t, got), want)
	}
	if want := int64(139966403 + 2344345); got.Size != want {
		t.Errorf("size %d, want %d", got.Size, want)
	}
	if f := got.Files[1].Content; f.URL() != "https://cdn.modrinth.com/data/P7dR8mSH/versions/abcdefgh/fabric-api-0.116.14%2B1.21.1.jar" || f.SHA512() != aHash {
		t.Errorf("the second is %s, hash %s", f.URL(), f.SHA512())
	}
}

// paths are where p's files go, with a space between them.
func paths(t testing.TB, p Pack) string {
	t.Helper()
	var list []string
	for _, f := range p.Files {
		at, err := f.Path()
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, at.String())
	}
	return strings.Join(list, " ")
}

func TestParsePack(t *testing.T) {
	tests := []struct {
		name       string
		give       string
		wantLoader loaders.Loader
		wantBuild  string
		wantFiles  string
	}{
		{name: "vanilla", give: anIndex(`"minecraft": "1.21.1"`), wantLoader: loaders.Vanilla},
		{name: "without files", give: strings.Replace(anIndex(`"minecraft": "1.21.1"`), "[]", "null", 1), wantLoader: loaders.Vanilla},
		{name: "fabric", give: anIndex(onFabric), wantLoader: loaders.Fabric, wantBuild: "0.20.1"},
		{name: "forge", give: anIndex(`"minecraft": "1.21.1", "forge": "52.1.22"`), wantLoader: loaders.Forge, wantBuild: "52.1.22"},
		{name: "neoforge", give: anIndex(`"minecraft": "1.21.1", "neoforge": "21.1.268"`), wantLoader: loaders.NeoForge, wantBuild: "21.1.268"},
		{
			name: "files for every side", wantLoader: loaders.Fabric, wantBuild: "0.20.1", wantFiles: "mods/a.jar mods/sub/b.jar world/datapacks/c.zip d.jar",
			give: anIndex(onFabric, packFile("mods/a.jar", "required", aMod, 1), packFile("mods/sub/b.jar", "optional", aMod, 1),
				packFile("world/datapacks/c.zip", "", aMod, 1), packFile("d.jar", "required", aMod, 0)),
		},
		{
			// It is not looked at, so nothing in it can be wrong.
			name: "a bad file that only players need", wantLoader: loaders.Fabric, wantBuild: "0.20.1",
			give: anIndex(onFabric, packFile("../x.exe", "unsupported", "https://example.com/x", -1)),
		},
		{
			name: "a file that Modrinth has too", wantLoader: loaders.Fabric, wantBuild: "0.20.1", wantFiles: "mods/a.jar",
			give: anIndex(onFabric, strings.Replace(packFile("mods/a.jar", "", aMod, 1), `["`, `["https://example.com/a.jar", "`, 1)),
		},
		{
			name: "files switched off", wantLoader: loaders.Fabric, wantBuild: "0.20.1", wantFiles: "mods/b.jar",
			give: anIndex(onFabric, packFile("mods/a.jar.disabled", "required", aMod, 1), packFile("mods/b.jar", "", aMod, 1),
				packFile("shaderpacks/c.zip.disabled", "", "https://example.com/c.zip", 1)),
		},
		{
			name: "the same file twice", wantLoader: loaders.Fabric, wantBuild: "0.20.1", wantFiles: "mods/a.jar",
			give: anIndex(onFabric, packFile("mods/a.jar", "", aMod, nodeapi.MaxPackSize), packFile("mods/a.jar", "", aMod, nodeapi.MaxPackSize)),
		},
		{
			name: "as big as allowed", wantLoader: loaders.Fabric, wantBuild: "0.20.1", wantFiles: "mods/a.jar mods/b.jar",
			give: anIndex(onFabric, packFile("mods/a.jar", "", aMod, nodeapi.MaxPackSize-1), packFile("mods/b.jar", "", aMod, 1)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePack([]byte(tt.give))
			if err != nil {
				t.Fatalf("parsePack: %v", err)
			}
			if got.Loader != tt.wantLoader || got.Game != "1.21.1" || got.Build != tt.wantBuild {
				t.Errorf("for %s %s %q, want %s 1.21.1 %q", got.Loader, got.Game, got.Build, tt.wantLoader, tt.wantBuild)
			}
			if paths(t, got) != tt.wantFiles {
				t.Errorf("files %q, want %q", paths(t, got), tt.wantFiles)
			}
		})
	}
}

func TestParsePackRefuses(t *testing.T) {
	file := func(path string) string { return anIndex(onFabric, packFile(path, "", aMod, 1)) }
	many := make([]string, nodeapi.MaxPackFiles+1)
	for i := range many {
		many[i] = packFile(fmt.Sprintf("mods/%d.jar", i), "", aMod, 0)
	}
	tests := []struct {
		name string
		give string
		want string // what the error names, for whoever chose the pack
	}{
		{name: "no JSON", give: "<html>"},
		{name: "files that are no list", give: strings.Replace(anIndex(onFabric), "[]", `"mods"`, 1), want: "no list"},
		{name: "a file that is none", give: anIndex(onFabric, "1")},
		{name: "another format", give: strings.Replace(anIndex(onFabric), `"formatVersion": 1`, `"formatVersion": 2`, 1), want: "format 2"},
		{name: "another game", give: strings.Replace(anIndex(onFabric), `"minecraft",`, `"hytale",`, 1), want: "hytale"},
		{name: "no Minecraft version", give: anIndex(`"fabric-loader": "0.20.1"`), want: "Minecraft version"},
		{name: "quilt", give: anIndex(`"minecraft": "1.21.1", "quilt-loader": "0.29.0"`), want: "quilt-loader"},
		{name: "two loaders", give: anIndex(onFabric + `, "forge": "52.1.22"`), want: "more than one loader"},
		{name: "a loader without a build", give: anIndex(`"minecraft": "1.21.1", "forge": ""`), want: "forge"},
		{name: "a file from another host", give: anIndex(onFabric, packFile("mods/a.jar", "", "https://example.com/a.jar", 1)), want: "mods/a.jar"},
		{name: "a file from nowhere", give: strings.Replace(file("mods/a.jar"), `"`+aMod+`"`, "", 1), want: "mods/a.jar"},
		{name: "a file outside the server", give: file("../a.jar"), want: "../a.jar"},
		{name: "a file further outside", give: file("mods/../../a.jar"), want: "mods/../../a.jar"},
		{name: "an absolute path", give: file("/etc/a.jar"), want: "/etc/a.jar"},
		{name: "a folder", give: file("mods/"), want: "mods/"},
		{name: "a file that is no mod or pack", give: file("mods/run.sh"), want: "mods/run.sh"},
		{name: "a file without its hash", give: strings.Replace(file("mods/a.jar"), aHash, "", 1), want: "mods/a.jar"},
		{name: "a file with a negative size", give: anIndex(onFabric, packFile("mods/a.jar", "", aMod, -1)), want: "mods/a.jar"},
		{
			name: "two files in one place", want: "mods/a.jar",
			give: anIndex(onFabric, packFile("mods/a.jar", "", aMod, 1), strings.Replace(packFile("mods/a.jar", "", aMod, 1), aHash, strings.Repeat("0b", 64), 1)),
		},
		{name: "too big a file", give: anIndex(onFabric, packFile("mods/a.jar", "", aMod, nodeapi.MaxPackSize+1)), want: "4 GiB"},
		{name: "too big in all", give: anIndex(onFabric, packFile("mods/a.jar", "", aMod, nodeapi.MaxPackSize), packFile("mods/b.jar", "", aMod, 1)), want: "4 GiB"},
		{name: "too many files", give: anIndex(onFabric, many...), want: "20000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePack([]byte(tt.give))
			if !errors.Is(err, ErrInvalidPack) || !strings.Contains(fmt.Sprint(err), tt.want) {
				t.Errorf("parsePack: %v; want ErrInvalidPack naming %q", err, tt.want)
			}
			if got.Loader != "" || got.Files != nil {
				t.Errorf("parsePack returned %+v with an error", got)
			}
		})
	}
}

func TestPackRefuses(t *testing.T) {
	good := anArchive(t, "modrinth.index.json", anIndex(onFabric))
	flipped := bytes.Clone(good) // a byte of the index, just after its name
	flipped[bytes.Index(good, []byte("modrinth.index.json"))+len("modrinth.index.json")+3] ^= 0xff
	bomb := anArchive(t, "modrinth.index.json", strings.Repeat(" ", maxPackIndex)+anIndex(onFabric))
	tests := []struct {
		name string
		url  string // "" for packURL
		size int64  // 0 for the archive's
		give []byte // nil for 404
		want error
	}{
		{name: "no archive", give: []byte(strings.Repeat("not a zip", 100)), want: ErrInvalidPack},
		{name: "an archive without an index", give: anArchive(t, "overrides/modrinth.index.json", "{}"), want: ErrInvalidPack},
		{name: "a broken index", give: flipped, want: ErrInvalidPack},
		{name: "a huge index", give: bomb, want: ErrInvalidPack},
		{name: "an index that is none", give: anArchive(t, "modrinth.index.json", "{}"), want: ErrInvalidPack},
		{name: "another host", url: "https://example.com/a.mrpack", give: good, want: ErrInvalidPack},
		{name: "no URL", url: "https://a b/", give: good, want: ErrInvalidPack},
		{name: "too big", size: nodeapi.MaxPackArchive + 1, give: good, want: ErrInvalidPack},
		{name: "empty", size: -1, give: good, want: ErrInvalidPack},
		{name: "no pack at all", url: " ", give: good, want: ErrInvalidPack},
		{name: "gone", size: 100, want: ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newTestClient(t, nil)
			cdn(t, c, func(w http.ResponseWriter, r *http.Request) {
				if tt.give == nil {
					http.NotFound(w, r)
					return
				}
				http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(tt.give))
			})
			at, size := tt.url, tt.size
			if at == "" {
				at = packURL
			}
			if size == 0 {
				size = int64(len(tt.give))
			}
			if got, err := c.Pack(t.Context(), packVersion(at, size)); !errors.Is(err, tt.want) || got.Loader != "" {
				t.Errorf("Pack = %+v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

// TestParsePackOfMillions: an index that lists files without end is refused
// before they fill the memory, also if none of them would be installed.
func TestParsePackOfMillions(t *testing.T) {
	for name, file := range map[string]string{"empty": `{}`, "switched off": `{"path":".disabled"}`} {
		t.Run(name, func(t *testing.T) {
			index := []byte(anIndex(onFabric, strings.Repeat(file+",", maxPackIndex/(len(file)+1))+file))
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := parsePack(index)
			runtime.ReadMemStats(&after)
			if !errors.Is(err, ErrInvalidPack) || !strings.Contains(fmt.Sprint(err), "20000") {
				t.Errorf("parsePack: %v; want ErrInvalidPack naming the limit", err)
			}
			if used := after.TotalAlloc - before.TotalAlloc; used > 32<<20 {
				t.Errorf("parsePack used %d MiB for an index of %d", used>>20, len(index)>>20)
			}
		})
	}
}

// TestPackModrinthDown: that Modrinth fails says nothing about the pack.
func TestPackModrinthDown(t *testing.T) {
	c, _ := newTestClient(t, nil)
	cdn(t, c, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	if _, err := c.Pack(t.Context(), packVersion(packURL, 100)); err == nil || errors.Is(err, ErrInvalidPack) || errors.Is(err, ErrNotFound) {
		t.Errorf("Pack = %v; want an error that is not the pack's", err)
	}
}

func FuzzParsePack(f *testing.F) {
	f.Add([]byte(testdata(f, "pack-index.json")))
	f.Add([]byte(anIndex(onFabric, packFile("mods/../a.jar", "optional", aMod, 1<<62))))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := parsePack(data)
		if err != nil {
			return
		}
		if _, err := loaders.ParseLoader(string(p.Loader)); err != nil || p.Game == "" {
			t.Errorf("a pack for %q, Minecraft %q", p.Loader, p.Game)
		}
		if p.Size < 0 || p.Size > nodeapi.MaxPackSize || len(p.Files) > nodeapi.MaxPackFiles {
			t.Errorf("a pack of %d bytes in %d files", p.Size, len(p.Files))
		}
		for _, file := range p.Files {
			at, err := file.Path()
			if err != nil {
				t.Fatal(err)
			}
			if again, err := nodeapi.ParseFilePath(at.String()); err != nil || again != at || at.IsRoot() {
				t.Errorf("a file at %q", at)
			}
			if u, err := url.Parse(file.Content.URL()); err != nil || !nodeapi.ContentDownloadable(u) {
				t.Errorf("a file from %q", file.Content.URL())
			}
		}
	})
}

// TestModpacks: a modpack is looked for without a loader or a Minecraft
// version, and is its .mrpack file.
func TestModpacks(t *testing.T) {
	mrpack := func(name string, primary bool) string {
		return fmt.Sprintf(`{"hashes": {"sha1": "x", "sha512": %q}, "url": "https://cdn.modrinth.com/data/a/%s", "filename": %q, "primary": %v, "size": 7}`, aHash, name, name, primary)
	}
	pack := strings.Replace(aVersion("YQpPe5Iu", "5FFgwNNP", "release", 2, "", mrpack("extra.mrpack", false), mrpack("main.mrpack", true), aFile("sign.zip", false, "")),
		`{`, `{"loaders": ["fabric"], "game_versions": ["1.21.1"],`, 1)
	c, s := newTestClient(t, map[string]string{
		"/search":                   `{"hits": [], "total_hits": 0}`,
		"/project/5FFgwNNP/version": "[" + pack + "," + aVersion("nopackxx", "5FFgwNNP", "release", 1, "") + "]",
		"/version/YQpPe5Iu":         pack,
		"/version/strangex":         `{"id": "../.."}`,
		"/tag/category":             `[{"name": "quests", "project_type": "modpack", "header": "categories"}, {"name": "worldgen", "project_type": "mod", "header": "categories"}]`,
	})
	target := Target{Kind: Modpack}
	if _, err := c.Search(t.Context(), target, Search{}); err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(s.queries[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `[["project_type:modpack"],["categories:fabric","categories:forge","categories:neoforge"],["server_side!=unsupported"]]`; q.Get("facets") != want {
		t.Errorf("searched for %s, want %s", q.Get("facets"), want)
	}
	list, err := c.Versions(t.Context(), "5FFgwNNP", target)
	if err != nil || len(list) != 1 || list[0].ID != "YQpPe5Iu" {
		t.Fatalf("Versions = %v, %v; want only the one with a pack", ids(list), err)
	}
	if q, _ := url.ParseQuery(s.queries[1]); q.Has("game_versions") || q.Get("loaders") != `["fabric","forge","neoforge"]` {
		t.Errorf("asked for versions with %s", s.queries[1])
	}
	v, err := c.Version(t.Context(), "YQpPe5Iu")
	if err != nil || v.archive.url != "https://cdn.modrinth.com/data/a/main.mrpack" || v.archive.size != 7 || v.archive.sha512 != aHash {
		t.Errorf("Version = %+v, %v", v, err)
	}
	if strings.Join(v.Loaders, " ") != "fabric" || strings.Join(v.Games, " ") != "1.21.1" {
		t.Errorf("it is for %q, %q", v.Loaders, v.Games)
	}
	if _, err := c.Version(t.Context(), "unknownx"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown version: %v, want ErrNotFound", err)
	}
	if v, err := c.Version(t.Context(), "strangex"); err == nil || v.ID != "" {
		t.Errorf("a version with a strange ID = %+v, %v", v, err)
	}
	groups, err := c.Categories(t.Context(), Modpack)
	if err != nil || len(groups) != 1 || len(groups[0].Categories) != 1 || groups[0].Categories[0] != "quests" {
		t.Errorf("Categories = %v, %v; want only those of modpacks", groups, err)
	}
}

// TestNoServerTakesAModpack: a pack is for a new server.
func TestNoServerTakesAModpack(t *testing.T) {
	for _, l := range loaders.All() {
		if _, err := ParseKind(l, string(Modpack)); !errors.Is(err, ErrUnknownKind) {
			t.Errorf("%s: %v, want ErrUnknownKind", l, err)
		}
	}
}
