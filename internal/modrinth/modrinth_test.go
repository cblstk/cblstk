package modrinth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
)

var fabric = Target{Kind: Mod, Loader: loaders.Fabric, Game: "26.4.1"}

const (
	lithium   ID = "gvQqBUqZ"
	fabricAPI ID = "P7dR8mSH"
)

// source stands in for Modrinth: each path answers with its body, or with
// 404. It keeps what it was asked.
type source struct {
	bodies  map[string]string
	queries []string // the last request's query, or body
}

func (s *source) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sent, _ := io.ReadAll(r.Body)
	s.queries = append(s.queries, r.URL.Query().Encode()+string(sent))
	body, ok := s.bodies[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func newTestClient(t *testing.T, bodies map[string]string) (*Client, *source) {
	t.Helper()
	s := &source{bodies: bodies}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c := NewClient()
	c.API = srv.URL
	return c, s
}

func testdata(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// aVersion is the JSON of a version of project, published on day, with one
// file, or with files if there are any.
func aVersion(id, project, channel string, day int, needs string, files ...string) string {
	if len(files) == 0 {
		files = []string{aFile(id+".jar", true, "")}
	}
	return fmt.Sprintf(`{"id": %q, "project_id": %q, "version_number": "v-%s", "version_type": %q, "date_published": "2026-12-%02dT00:00:00Z", "files": [%s], "dependencies": [%s]}`,
		id, project, id, channel, day, strings.Join(files, ","), needs)
}

func aFile(name string, primary bool, extra string) string {
	kind := "null"
	if extra != "" {
		kind = `"` + extra + `"`
	}
	return fmt.Sprintf(`{"hashes": {"sha1": "ab", "sha512": %q}, "url": "https://cdn.modrinth.com/data/x/%s", "filename": %q, "primary": %t, "size": 5, "file_type": %s}`,
		strings.Repeat("ab", 64), name, name, primary, kind)
}

func needs(project, version, kind string) string {
	return fmt.Sprintf(`{"project_id": %s, "version_id": %s, "dependency_type": %q}`, orNull(project), orNull(version), kind)
}

func orNull(s string) string {
	if s == "" {
		return "null"
	}
	return `"` + s + `"`
}

func ids(list []Version) []ID {
	var out []ID
	for _, v := range list {
		out = append(out, v.ID)
	}
	return out
}

func TestParseID(t *testing.T) {
	if got, err := ParseID("gvQqBUqZ"); err != nil || got != lithium {
		t.Errorf("ParseID = %q, %v", got, err)
	}
	for _, bad := range []string{"", "lithium", "gvQqBUqZ1", "gvQq/UqZ", "../../ab"} {
		if got, err := ParseID(bad); !errors.Is(err, ErrInvalidID) || got != "" {
			t.Errorf("ParseID(%q) = %q, %v; want ErrInvalidID", bad, got, err)
		}
	}
}

func TestParseKind(t *testing.T) {
	want := map[loaders.Loader][]Kind{
		loaders.Vanilla: {DataPack, ResourcePack}, loaders.Paper: {Plugin, DataPack, ResourcePack},
		loaders.Fabric: {Mod, DataPack, ResourcePack}, loaders.Forge: {Mod, DataPack, ResourcePack},
		loaders.NeoForge: {Mod, DataPack, ResourcePack}, "": nil,
	}
	for l, takes := range want {
		if got := Kinds(l); !slices.Equal(got, takes) {
			t.Errorf("Kinds(%q) = %v, want %v", l, got, takes)
		}
		for _, k := range []Kind{Mod, Plugin, DataPack, ResourcePack, "modpack", ""} {
			got, err := ParseKind(l, string(k))
			if ok := slices.Contains(takes, k); ok != (err == nil) || ok && got != k || !ok && !errors.Is(err, ErrUnknownKind) {
				t.Errorf("ParseKind(%q, %q) = %q, %v", l, k, got, err)
			}
		}
	}
}

func TestIsFile(t *testing.T) {
	for _, tt := range []struct {
		kind Kind
		name string
		want bool
	}{
		{Mod, "a.jar", true}, {Mod, "a.zip", false}, {Mod, "a.jar.disabled", true}, {Mod, "a.zip.disabled", false}, {Mod, "a.disabled", false},
		{Mod, "a.jar.disabled.disabled", false}, {Plugin, "a.jar.disabled", true}, {DataPack, "a.zip.disabled", true}, {DataPack, "a.jar", false},
	} {
		if got := tt.kind.IsFile(tt.name); got != tt.want {
			t.Errorf("%s.IsFile(%q) = %t, want %t", tt.kind, tt.name, got, tt.want)
		}
	}
}

func TestSearch(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/search": testdata(t, "search.json")})
	got, err := c.Search(t.Context(), fabric, Search{Words: "lithium", Offset: 40})
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 20 || len(got.Projects) != 2 {
		t.Fatalf("Search = %+v, want 2 projects of 20", got)
	}
	first := got.Projects[0]
	if first.ID != lithium || first.Title != "Lithium" || first.Side != SideAny || first.Downloads != 154093422 ||
		!strings.HasPrefix(first.Description, "No-compromises") || first.URL() != "https://modrinth.com/project/gvQqBUqZ" {
		t.Errorf("the first project = %+v", first)
	}
	if first.Author != "jellysquid3" || first.Icon.Path() != "/data/gvQqBUqZ/bcc8686c13af0143adf4285d741256af824f70b7_96.webp" {
		t.Errorf("the first project is by %q with icon %q", first.Author, first.Icon.Path())
	}
	if first.Followers != 24874 || first.Created.Format(time.DateOnly) != "2021-01-03" || first.Updated.Format(time.DateOnly) != "2026-12-17" {
		t.Errorf("the first project has %d followers, is from %v and was updated %v", first.Followers, first.Created, first.Updated)
	}
	if got.Projects[1].Side != SideServer {
		t.Errorf("the second project's side = %v, want the server's", got.Projects[1].Side)
	}
	for _, part := range []string{"query=lithium", "offset=40", "limit=20", "index=relevance"} {
		if !strings.Contains(s.queries[0], part) {
			t.Errorf("Modrinth was asked %q, want %q in it", s.queries[0], part)
		}
	}
}

func TestSearchLeavesOutWhatIsNoUse(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/search": `{"total_hits": 3, "hits": [
		{"project_id": "aaaaaaaa", "title": "For clients", "environment": ["client_only"]},
		{"project_id": "../../..", "title": "No ID", "environment": ["server_only"]},
		{"project_id": "bbbbbbbb", "title": "Does not say", "environment": []}]}`})
	got, err := c.Search(t.Context(), fabric, Search{Words: strings.Repeat("é", 80)})
	if err != nil || len(got.Projects) != 1 || got.Projects[0].Title != "Does not say" {
		t.Errorf("Search = %+v, %v; want only the last project", got, err)
	}
	if n := strings.Count(s.queries[0], "%C3%A9"); n != 50 {
		t.Errorf("%d letters of the query were sent, want the 50 in its first 100 bytes", n)
	}
	if _, err := c.Search(t.Context(), fabric, Search{}); err != nil || strings.Contains(s.queries[1], "query=") || !strings.Contains(s.queries[1], "index=downloads") {
		t.Errorf("without words Modrinth was asked %q, %v; want the most popular", s.queries[1], err)
	}
}

func TestSearchSort(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/search": `{}`})
	tests := []struct {
		sort               Sort
		withWords, without string // the index asked for
	}{
		{sort: "", withWords: "relevance", without: "downloads"},
		{sort: SortRelevance, withWords: "relevance", without: "downloads"},
		{sort: SortDownloads, withWords: "downloads", without: "downloads"},
		{sort: SortFollowers, withWords: "follows", without: "follows"},
		{sort: SortNewest, withWords: "newest", without: "newest"},
		{sort: SortUpdated, withWords: "updated", without: "updated"},
	}
	for _, tt := range tests {
		for words, want := range map[string]string{"ore": tt.withWords, "": tt.without} {
			s.queries = nil
			_, err := c.Search(t.Context(), fabric, Search{Words: words, Sort: tt.sort})
			if err != nil {
				t.Fatal(err)
			}
			q, err := url.ParseQuery(s.queries[0])
			if got := q.Get("index"); err != nil || got != want {
				t.Errorf("sorted by %q with words %q, Modrinth was asked for index %q, %v; want %q", tt.sort, words, got, err, want)
			}
		}
	}
}

func TestParseSort(t *testing.T) {
	for give, want := range map[string]Sort{
		"": SortRelevance, "relevance": SortRelevance, "downloads": SortDownloads, "follows": SortFollowers, "newest": SortNewest, "updated": SortUpdated,
	} {
		if got, err := ParseSort(give); err != nil || got != want {
			t.Errorf("ParseSort(%q) = %q, %v; want %q", give, got, err, want)
		}
	}
	for _, bad := range []string{"Newest", "followers", "newest ", "newest&limit=100"} {
		if got, err := ParseSort(bad); !errors.Is(err, ErrInvalidSort) || got != "" {
			t.Errorf("ParseSort(%q) = %q, %v; want ErrInvalidSort", bad, got, err)
		}
	}
}

func TestSearchCategories(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/search": `{}`})
	if _, err := c.Search(t.Context(), fabric, Search{Categories: []Category{"worldgen", "512x+"}}); err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(s.queries[0])
	if got := q.Get("facets"); err != nil || !strings.HasSuffix(got, `,["categories:worldgen"],["categories:512x+"]]`) || !strings.HasPrefix(got, `[["versions:`) {
		t.Errorf("facets = %s, %v; want both categories besides the rest", got, err)
	}
}

func TestParseCategory(t *testing.T) {
	for _, give := range []string{"worldgen", "game-mechanics", "8x-", "512x+"} {
		if got, err := ParseCategory(give); err != nil || string(got) != give {
			t.Errorf("ParseCategory(%q) = %q, %v", give, got, err)
		}
	}
	for _, bad := range []string{"", "Worldgen", "a b", `a"]`, "a:b", "a!=b", strings.Repeat("a", 33)} {
		if got, err := ParseCategory(bad); !errors.Is(err, ErrInvalidCategory) || got != "" {
			t.Errorf("ParseCategory(%q) = %q, %v; want ErrInvalidCategory", bad, got, err)
		}
	}
}

func TestCategories(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/tag/category": testdata(t, "categories.json")})
	now := time.Now()
	c.now = func() time.Time { return now }
	mods := "categories: adventure cursed decoration economy equipment food game-mechanics library magic management minigame mobs optimization social storage technology transportation utility worldgen"
	packs := "categories: combat cursed decoration modded realistic simplistic themed tweaks utility vanilla-like\n" +
		"features: audio blocks core-shaders entities environment equipment fonts gui items locale models\n" +
		"resolutions: 8x- 16x 32x 48x 64x 128x 256x 512x+"
	// Plugins and data packs are sorted into the categories of mods.
	for kind, want := range map[Kind]string{Mod: mods, Plugin: mods, DataPack: mods, ResourcePack: packs} {
		groups, err := c.Categories(t.Context(), kind)
		var lines []string
		for _, g := range groups {
			line := g.Name + ":"
			for _, category := range g.Categories {
				line += " " + string(category)
			}
			lines = append(lines, line)
		}
		if got := strings.Join(lines, "\n"); err != nil || got != want {
			t.Errorf("Categories(%s) =\n%s\n%v; want\n%s", kind, got, err, want)
		}
	}
	if len(s.queries) != 1 {
		t.Errorf("Modrinth was asked %d times, want once for a day", len(s.queries))
	}
	now = now.Add(categoriesFor - 1)
	if _, err := c.Categories(t.Context(), Mod); err != nil || len(s.queries) != 1 {
		t.Errorf("within the day: %v, asked %d times; want no more", err, len(s.queries))
	}
	now = now.Add(1)
	if _, err := c.Categories(t.Context(), Mod); err != nil || len(s.queries) != 2 {
		t.Errorf("a day later: %v, asked %d times; want again", err, len(s.queries))
	}
}

func TestCategoriesOfABrokenAnswer(t *testing.T) {
	c, _ := newTestClient(t, map[string]string{"/tag/category": `[{"name": "a\"]", "project_type": "mod", "header": "categories"}, {"name": "ok", "project_type": "mod", "header": "categories"}]`})
	if got, err := c.Categories(t.Context(), Mod); err != nil || len(got) != 1 || !slices.Equal(got[0].Categories, []Category{"ok"}) {
		t.Errorf("Categories = %v, %v; want only the one that is a name", got, err)
	}
	c, _ = newTestClient(t, map[string]string{"/tag/category": `<html>`})
	if got, err := c.Categories(t.Context(), Mod); err == nil || got != nil {
		t.Errorf("Categories = %v, %v; want an error", got, err)
	}
}

func TestSearchFilters(t *testing.T) {
	tests := []struct {
		kind   Kind
		loader loaders.Loader
		want   string
	}{
		{Mod, loaders.NeoForge, `[["versions:26.4.1"],["project_type:mod"],["categories:neoforge"],["server_side!=unsupported"]]`},
		{Plugin, loaders.Paper, `[["versions:26.4.1"],["project_type:plugin"],["categories:paper","categories:spigot","categories:bukkit"],["server_side!=unsupported"]]`},
		{DataPack, loaders.Vanilla, `[["versions:26.4.1"],["categories:datapack"]]`},
		{ResourcePack, loaders.Fabric, `[["versions:26.4.1"],["project_type:resourcepack"]]`},
	}
	for _, tt := range tests {
		if got := facets(Target{Kind: tt.kind, Loader: tt.loader, Game: "26.4.1"}, nil); got != tt.want {
			t.Errorf("a search for a %s on %s filters by %s, want %s", tt.kind, tt.loader, got, tt.want)
		}
	}
}

func TestVersions(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/project/gvQqBUqZ/version": testdata(t, "lithium-versions.json")})
	got, err := c.Versions(t.Context(), lithium, fabric)
	if err != nil || len(got) != 2 {
		t.Fatalf("Versions = %v, %v; want 2", got, err)
	}
	v := got[0]
	if v.ID != "8yeb3Imo" || v.Project != lithium || v.Number != "mc26.4-0.27.1-fabric" || v.Channel != Release || v.Published.IsZero() {
		t.Errorf("the newest version = %+v", v)
	}
	f, ok := v.File(Mod)
	if !ok || f.File() != "lithium-fabric-0.27.1+mc26.4.jar" || f.Size != 926695 || !strings.HasPrefix(f.SHA512(), "fa48f8b2") ||
		f.SHA1 != "990e22075068ae96cbf3c2f4400fd8e1fc893f64" {
		t.Errorf("its file = %+v, %v", f, ok)
	}
	if want := "game_versions=%5B%2226.4.1%22%5D&include_changelog=false&loaders=%5B%22fabric%22%5D"; s.queries[0] != want {
		t.Errorf("Modrinth was asked %q, want %q", s.queries[0], want)
	}
	if _, err := c.Versions(t.Context(), "zzzzzzzz", fabric); !errors.Is(err, ErrNotFound) {
		t.Errorf("Versions of no project: %v, want ErrNotFound", err)
	}
}

func TestVersionsAreNewestFirstAndUsable(t *testing.T) {
	c, _ := newTestClient(t, map[string]string{"/project/gvQqBUqZ/version": "[" + strings.Join([]string{
		aVersion("older000", "gvQqBUqZ", "release", 1, ""),
		aVersion("newer000", "gvQqBUqZ", "beta", 3, ""),
		aVersion("noid", "gvQqBUqZ", "release", 4, ""),
		aVersion("nojar000", "gvQqBUqZ", "release", 5, "", aFile("pack.zip", true, "")),
		aVersion("sources0", "gvQqBUqZ", "release", 6, "", aFile("a-sources.jar", false, "sources-jar")),
		strings.ReplaceAll(aVersion("elsewher", "gvQqBUqZ", "release", 7, ""), "cdn.modrinth.com", "example.com"),
	}, ",") + "]"})
	got, err := c.Versions(t.Context(), lithium, fabric)
	if want := []ID{"newer000", "older000"}; err != nil || !slices.Equal(ids(got), want) {
		t.Fatalf("Versions = %v, %v; want %v", ids(got), err, want)
	}
	if v, ok := Newest(got); !ok || v.ID != "older000" {
		t.Errorf("Newest = %v, %v; want the release, not the later beta", v.ID, ok)
	}
	if v, ok := Newest(got[1:]); !ok || v.ID != "older000" {
		t.Errorf("Newest = %v, %v; want the release, which is first now", v.ID, ok)
	}
	if v, ok := Newest(got[:1]); !ok || v.ID != got[0].ID {
		t.Errorf("Newest of a beta = %v, %v; want it, as there is no release", v.ID, ok)
	}
	if v, ok := Newest(nil); ok || v.ID != "" {
		t.Errorf("Newest of nothing = %v, want none", v.ID)
	}
}

func TestFile(t *testing.T) {
	version := func(files ...string) Version {
		var raw rawVersion
		if err := json.Unmarshal([]byte(aVersion("aaaaaaaa", "bbbbbbbb", "release", 1, "", files...)), &raw); err != nil {
			t.Fatal(err)
		}
		v, ok := raw.version()
		if !ok {
			t.Fatal("no version")
		}
		return v
	}
	tests := []struct {
		name  string
		files []string
		kind  Kind
		want  string
	}{
		{name: "the main one", files: []string{aFile("a.jar", false, ""), aFile("b.jar", true, "")}, kind: Mod, want: "b.jar"},
		{name: "the first, if none is", files: []string{aFile("a.jar", false, ""), aFile("b.jar", false, "")}, kind: Plugin, want: "a.jar"},
		{name: "of the kind asked for", files: []string{aFile("a.jar", true, ""), aFile("b.zip", false, "")}, kind: DataPack, want: "b.zip"},
		{name: "a resource pack", files: []string{aFile("b.zip", true, "")}, kind: ResourcePack, want: "b.zip"},
		{name: "none", files: []string{aFile("b.zip", true, "")}, kind: Mod},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok := version(tt.files...).File(tt.kind); ok != (tt.want != "") || got.File() != tt.want {
				t.Errorf("File(%s) = %q, %v; want %q", tt.kind, got.File(), ok, tt.want)
			}
		})
	}
}

func TestSideOf(t *testing.T) {
	tests := []struct {
		give []string
		want Side
	}{
		{nil, SideUnknown},
		{[]string{"unknown", "something new"}, SideUnknown},
		{[]string{"client_only"}, SideClient},
		{[]string{"singleplayer_only"}, SideClient},
		{[]string{"dedicated_server_only"}, SideServer},
		{[]string{"server_only", "client_only"}, SideServer},
		{[]string{"server_only", "server_only_client_optional"}, SideAny},
		{[]string{"client_or_server"}, SideAny},
		{[]string{"client_or_server_prefers_both"}, SideAny},
		{[]string{"client_only_server_optional"}, SidePlayers},
		{[]string{"client_and_server", "server_only"}, SideBoth},
	}
	for _, tt := range tests {
		if got := sideOf(tt.give); got != tt.want {
			t.Errorf("sideOf(%v) = %v, want %v", tt.give, got, tt.want)
		}
	}
}

func TestProjects(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/projects": `[{"id": "gvQqBUqZ", "title": "Lithium"}, {"id": "no", "title": "?"}]`})
	many := slices.Repeat([]ID{lithium}, batch+1)
	got, err := c.Projects(t.Context(), many)
	if err != nil || len(got) != 1 || got[lithium].Title != "Lithium" {
		t.Errorf("Projects = %v, %v; want Lithium", got, err)
	}
	if len(s.queries) != 2 {
		t.Errorf("%d requests for %d projects, want 2", len(s.queries), len(many))
	}
	if got, err := c.Projects(t.Context(), nil); err != nil || len(got) != 0 || len(s.queries) != 2 {
		t.Errorf("Projects of none = %v, %v; want no request", got, err)
	}
}

func TestIdentify(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/version_files": `{"aa": ` + aVersion("8yeb3Imo", "gvQqBUqZ", "release", 1, "") + `, "cc": {"id": "bad"}}`})
	got, err := c.Identify(t.Context(), []string{"aa", "bb"})
	if err != nil || len(got) != 1 || got["aa"].Project != lithium {
		t.Errorf("Identify = %v, %v; want Lithium for aa", got, err)
	}
	if want := `{"hashes":["aa","bb"],"algorithm":"sha512"}`; s.queries[0] != want {
		t.Errorf("Modrinth was asked %s, want %s", s.queries[0], want)
	}
}

func TestLatest(t *testing.T) {
	c, s := newTestClient(t, map[string]string{"/version_files/update": `{"aa": ` + aVersion("8yeb3Imo", "gvQqBUqZ", "release", 1, "") +
		`, "bb": ` + aVersion("aaaaaaaa", "bbbbbbbb", "release", 1, "", aFile("only-a.zip", true, "")) + `}`})
	got, err := c.Latest(t.Context(), fabric, []string{"aa", "bb"}, true)
	if err != nil || len(got) != 1 || got["aa"].ID != "8yeb3Imo" {
		t.Errorf("Latest = %v, %v; want the one with a jar", got, err)
	}
	if _, err := c.Latest(t.Context(), fabric, []string{"aa"}, false); err != nil {
		t.Error(err)
	}
	want := []string{
		`{"hashes":["aa","bb"],"algorithm":"sha512","loaders":["fabric"],"game_versions":["26.4.1"],"version_types":["release"]}`,
		`{"hashes":["aa"],"algorithm":"sha512","loaders":["fabric"],"game_versions":["26.4.1"]}`,
	}
	if !slices.Equal(s.queries, want) {
		t.Errorf("Modrinth was asked %q, want %q", s.queries, want)
	}
}

// TestFailures: no answer, or one that is no JSON, is an error from every
// lookup, and says it when Modrinth wants fewer requests.
func TestFailures(t *testing.T) {
	calls := map[string]func(*Client) error{
		"search":   func(c *Client) error { _, err := c.Search(t.Context(), fabric, Search{}); return err },
		"versions": func(c *Client) error { _, err := c.Versions(t.Context(), lithium, fabric); return err },
		"projects": func(c *Client) error { _, err := c.Projects(t.Context(), []ID{lithium}); return err },
		"identify": func(c *Client) error { _, err := c.Identify(t.Context(), []string{"aa"}); return err },
		"latest":   func(c *Client) error { _, err := c.Latest(t.Context(), fabric, []string{"aa"}, true); return err },
		"plan": func(c *Client) error {
			_, err := c.Plan(t.Context(), fabric, Version{Needs: []Dependency{{Project: lithium}}}, nil)
			return err
		},
		"plan by version": func(c *Client) error {
			_, err := c.Plan(t.Context(), fabric, Version{Needs: []Dependency{{Version: "8yeb3Imo"}}}, nil)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			answer := func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "slow down", http.StatusTooManyRequests) }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))
			defer srv.Close()
			c := NewClient()
			c.API = srv.URL
			if err := call(c); !errors.Is(err, metadata.ErrTooMany) {
				t.Errorf("rate limited: %v, want ErrTooMany", err)
			}
			answer = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }
			if err := call(c); err == nil {
				t.Error("an answer that is no JSON passed")
			}
		})
	}
}

func TestPlan(t *testing.T) {
	const a, b, d, e = "aaaaaaaa", "bbbbbbbb", "dddddddd", "eeeeeeee"
	tests := []struct {
		name      string
		needs     string            // of the version of a to install
		versions  map[string]string // by project
		have      []Version
		want      []ID // versions added after a's
		missing   []ID
		conflicts []ID
	}{
		{name: "nothing"},
		{name: "a project that needs another", needs: needs(b, "", "required"), versions: map[string]string{
			b: aVersion("bbbbbbb1", b, "release", 1, needs(d, "", "required")),
			d: aVersion("ddddddd1", d, "release", 1, ""),
		}, want: []ID{"bbbbbbb1", "ddddddd1"}},
		{name: "a loop", needs: needs(b, "", "required"), versions: map[string]string{
			b: aVersion("bbbbbbb1", b, "release", 1, needs(a, "", "required")),
		}, want: []ID{"bbbbbbb1"}},
		{name: "only what is required", needs: needs(b, "", "optional") + "," + needs(d, "", "embedded")},
		{name: "what the server has", needs: needs(b, "", "required"), have: []Version{{Project: b}}},
		{name: "the version it names", needs: needs(b, "bbbbbbb1", "required"), versions: map[string]string{
			b: aVersion("bbbbbbb2", b, "release", 2, "") + "," + aVersion("bbbbbbb1", b, "release", 1, ""),
		}, want: []ID{"bbbbbbb1"}},
		{name: "the release, if that doesn't fit", needs: needs(b, "bbbbbbb9", "required"), versions: map[string]string{
			b: aVersion("bbbbbbb2", b, "beta", 2, "") + "," + aVersion("bbbbbbb1", b, "release", 1, ""),
		}, want: []ID{"bbbbbbb1"}},
		{name: "a beta, without a release", needs: needs(b, "", "required"), versions: map[string]string{
			b: aVersion("bbbbbbb1", b, "beta", 1, ""),
		}, want: []ID{"bbbbbbb1"}},
		{name: "nothing for this Minecraft, or gone", needs: needs(b, "", "required") + "," + needs(d, "", "required"),
			versions: map[string]string{b: ""}, missing: []ID{b, d}},
		{name: "by version alone", needs: needs("", "bbbbbbb1", "required") + "," + needs("", "gone0000", "required"), versions: map[string]string{
			b: aVersion("bbbbbbb1", b, "release", 1, ""),
		}, want: []ID{"bbbbbbb1"}},
		{name: "conflicts, both ways", needs: needs(b, "", "incompatible") + "," + needs(d, "", "incompatible"),
			have:      []Version{{Project: b}, {Project: e, Needs: []Dependency{{Project: a, Conflict: true}}}},
			conflicts: []ID{b, e}},
		{name: "a conflict of what it replaces", have: []Version{{Project: a, Needs: []Dependency{{Project: a, Conflict: true}}}}},
		{name: "a conflict in the old version alone", have: []Version{{Project: a, Needs: []Dependency{{Project: b, Conflict: true}}}, {Project: b}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bodies := map[string]string{
				"/project/" + a + "/version": "[" + aVersion("aaaaaaa1", a, "release", 1, tt.needs) + "]",
				"/version/bbbbbbb1":          aVersion("bbbbbbb1", b, "release", 1, ""),
			}
			for project, list := range tt.versions {
				bodies["/project/"+project+"/version"] = "[" + list + "]"
			}
			c, _ := newTestClient(t, bodies)
			list, err := c.Versions(t.Context(), a, fabric)
			if err != nil || len(list) != 1 {
				t.Fatalf("Versions = %v, %v", list, err)
			}
			got, err := c.Plan(t.Context(), fabric, list[0], tt.have)
			if err != nil {
				t.Fatal(err)
			}
			if want := append([]ID{"aaaaaaa1"}, tt.want...); !slices.Equal(ids(got.Add), want) {
				t.Errorf("Add = %v, want %v", ids(got.Add), want)
			}
			if !slices.Equal(got.Missing, tt.missing) || !slices.Equal(got.Conflicts, tt.conflicts) {
				t.Errorf("missing %v and conflicts %v, want %v and %v", got.Missing, got.Conflicts, tt.missing, tt.conflicts)
			}
		})
	}
}

// TestPlanOfARealMod: Veinminer needs two projects, one of them Fabric API.
func TestPlanOfARealMod(t *testing.T) {
	c, _ := newTestClient(t, map[string]string{
		"/project/OhduvhIc/version": testdata(t, "veinminer-versions.json"),
		"/project/Ha28R6CL/version": "[" + aVersion("kotlin00", "Ha28R6CL", "release", 1, needs(string(fabricAPI), "", "required")) + "]",
		"/project/P7dR8mSH/version": "[" + aVersion("api00000", string(fabricAPI), "release", 1, "") + "]",
	})
	list, err := c.Versions(t.Context(), "OhduvhIc", fabric)
	if err != nil || len(list) != 1 {
		t.Fatalf("Versions = %v, %v", list, err)
	}
	got, err := c.Plan(t.Context(), fabric, list[0], nil)
	if want := []ID{"8NK9x1R9", "kotlin00", "api00000"}; err != nil || !slices.Equal(ids(got.Add), want) {
		t.Errorf("Plan adds %v, %v; want %v", ids(got.Add), err, want)
	}
}

// TestPlanLooksUpOnlySoMuch: whoever wrote a version says what it needs, and
// must not make cblstk ask Modrinth without end.
func TestPlanLooksUpOnlySoMuch(t *testing.T) {
	for name, need := range map[string]func(ID) Dependency{
		"projects that are gone": func(id ID) Dependency { return Dependency{Project: id} },
		"versions that are gone": func(id ID) Dependency { return Dependency{Version: id} },
	} {
		t.Run(name, func(t *testing.T) {
			v := Version{ID: "aaaaaaaa", Project: "aaaaaaaa"}
			for i := range 10 * maxLookups {
				v.Needs = append(v.Needs, need(ID(fmt.Sprintf("need%04d", i))))
			}
			c, s := newTestClient(t, nil)
			if _, err := c.Plan(t.Context(), fabric, v, nil); !errors.Is(err, ErrTooMuch) || len(s.queries) != maxLookups {
				t.Errorf("Plan: %v after %d requests, want ErrTooMuch after %d", err, len(s.queries), maxLookups)
			}
		})
	}
}

func TestPlanEnds(t *testing.T) {
	for n, wantErr := range map[int]bool{maxLookups: false, maxLookups + 1: true} {
		v := Version{ID: "aaaaaaaa", Project: "aaaaaaaa"}
		bodies := map[string]string{}
		for i := range n {
			id := fmt.Sprintf("need%04d", i)
			v.Needs = append(v.Needs, Dependency{Project: ID(id)})
			bodies["/project/"+id+"/version"] = "[" + aVersion(id, id, "release", 1, "") + "]"
		}
		c, _ := newTestClient(t, bodies)
		got, err := c.Plan(t.Context(), fabric, v, nil)
		if wantErr != errors.Is(err, ErrTooMuch) || !wantErr && len(got.Add) != n+1 {
			t.Errorf("Plan with %d needs = %d versions, %v; want ErrTooMuch: %v", n, len(got.Add), err, wantErr)
		}
	}
}

func FuzzVersion(f *testing.F) {
	f.Add([]byte(aVersion("8yeb3Imo", "gvQqBUqZ", "release", 1, needs("bbbbbbbb", "", "required"))))
	f.Add([]byte(`{"id": "../../..", "project_id": "a", "files": [{"url": "http://x/"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var raw rawVersion
		if json.Unmarshal(data, &raw) != nil {
			return
		}
		v, ok := raw.version()
		if !ok {
			return
		}
		if !idPattern.MatchString(string(v.ID)) || !idPattern.MatchString(string(v.Project)) {
			t.Errorf("a version called %q of %q", v.ID, v.Project)
		}
		for _, k := range []Kind{Mod, Plugin, DataPack, ResourcePack} {
			if f, ok := v.File(k); ok && (strings.Contains(f.File(), "/") || !strings.HasPrefix(f.URL(), "https://cdn.modrinth.com")) {
				t.Errorf("a file %q from %q", f.File(), f.URL())
			}
		}
	})
}

func TestProjectOfFile(t *testing.T) {
	for give, want := range map[string]ID{
		"https://cdn.modrinth.com/data/gvQqBUqZ/versions/8yeb3Imo/pack.zip": lithium,
		"https://cdn.modrinth.com/data/short/versions/8yeb3Imo/pack.zip":    "",
		"https://cdn.modrinth.com/data/gvQqBUqZ":                            "",
		"https://cdn.modrinth.com/data/gvQqBUqZ/versions/8yeb3Imo":          "",
		"https://example.com/data/gvQqBUqZ/versions/8yeb3Imo/pack.zip":      "",
		"": "",
	} {
		if got, ok := ProjectOfFile(give); got != want || ok != (want != "") {
			t.Errorf("ProjectOfFile(%q) = %q, %v; want %q", give, got, ok, want)
		}
	}
}

func TestVersionOfFile(t *testing.T) {
	for give, want := range map[string]ID{
		"https://cdn.modrinth.com/data/gvQqBUqZ/versions/8yeb3Imo/pack.zip": "8yeb3Imo",
		"https://cdn.modrinth.com/data/gvQqBUqZ/versions/1.0/pack.zip":      "", // as older files have it
		"https://cdn.modrinth.com/data/gvQqBUqZ/images/8yeb3Imo/pack.zip":   "",
		"https://cdn.modrinth.com/data/gvQqBUqZ/versions/8yeb3Imo":          "",
		"https://example.com/data/gvQqBUqZ/versions/8yeb3Imo/pack.zip":      "",
	} {
		if got, ok := VersionOfFile(give); got != want || ok != (want != "") {
			t.Errorf("VersionOfFile(%q) = %q, %v; want %q", give, got, ok, want)
		}
	}
}
