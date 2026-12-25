package panel

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// siteVersion is a version on the test's Modrinth. Its file's content is its ID.
type siteVersion struct {
	id, project string
	day         int    // of its publication: later is newer
	channel     string // "" for release
	loader      string // "" for fabric
	games       string // "" for 26.3, which the fixture's server has
	file        string // "" for <project>-<day>.jar
	pack        string // the index of the modpack it is, "" for none
	needs       string // a project it requires
	conflicts   string // a project it doesn't go with
}

func (r siteVersion) fileName() string {
	if r.pack != "" {
		return r.project + ".mrpack"
	}
	if r.file != "" {
		return r.file
	}
	return fmt.Sprintf("%s-%d.jar", r.project, r.day)
}

func (r siteVersion) url() string {
	return "https://cdn.modrinth.com/data/" + r.project + "/versions/" + r.id + "/" + r.fileName()
}

// archive is the modpack's file: an archive with only its index.
func (r siteVersion) archive() string {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, _ := w.Create("modrinth.index.json") // a buffer never fails
	_, _ = f.Write([]byte(r.pack))
	_ = w.Close()
	return b.String()
}

func (r siteVersion) json() map[string]any {
	size := len(r.id)
	if r.pack != "" {
		size = len(r.archive())
	}
	channel, needs := r.channel, []map[string]any{}
	if channel == "" {
		channel = "release"
	}
	for project, kind := range map[string]string{r.needs: "required", r.conflicts: "incompatible"} {
		if project != "" {
			needs = append(needs, map[string]any{"project_id": project, "dependency_type": kind})
		}
	}
	return map[string]any{
		"loaders": []string{cmp.Or(r.loader, "fabric")}, "game_versions": strings.Fields(cmp.Or(r.games, "26.3")),
		"id": r.id, "project_id": r.project, "version_number": "v" + r.id, "version_type": channel,
		"date_published": fmt.Sprintf("2026-12-%02dT00:00:00Z", r.day), "dependencies": needs,
		"files": []map[string]any{{
			"url": r.url(), "filename": r.fileName(), "primary": true, "size": size,
			"hashes": map[string]string{"sha1": "5a1" + r.id, "sha512": sum512(r.id)},
		}},
	}
}

// fits reports whether r is for one of loaders, a version in games and a
// channel in channels; none means any.
func (r siteVersion) fits(loaders, games, channels []string) bool {
	has := func(list []string, have ...string) bool {
		return len(list) == 0 || slices.ContainsFunc(have, func(s string) bool { return slices.Contains(list, s) })
	}
	loader, game, channel := r.loader, r.games, r.channel
	if loader == "" {
		loader = "fabric"
	}
	if game == "" {
		game = "26.3"
	}
	if channel == "" {
		channel = "release"
	}
	return has(loaders, loader) && has(games, strings.Fields(game)...) && has(channels, channel)
}

// site is a Modrinth that has some releases. A project is called after its
// ID, in capitals.
type site struct {
	releases []siteVersion
	down     bool
	searched []string // the queries of searches
	untagged bool     // the categories can't be read
	unsigned bool     // the authors can't be read
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.down {
		http.Error(w, "down", http.StatusBadGateway)
		return
	}
	var q struct {
		Hashes   []string `json:"hashes"`
		Loaders  []string `json:"loaders"`
		Games    []string `json:"game_versions"`
		Channels []string `json:"version_types"`
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	list := func(name string) (l []string) {
		_ = json.Unmarshal([]byte(r.URL.Query().Get(name)), &l)
		return l
	}
	project := func(id string) map[string]any {
		return map[string]any{"id": id, "title": strings.ToUpper(id), "environment": []string{"server_only"}}
	}
	var answer any
	switch path := r.URL.Path; {
	case path == "/search":
		s.searched = append(s.searched, r.URL.Query().Encode())
		answer = map[string]any{"total_hits": 41, "hits": []any{project("aaaaaaaa")}}
	case path == "/tag/category":
		if s.untagged {
			http.Error(w, "no tags", http.StatusInternalServerError)
			return
		}
		answer = []any{map[string]any{"name": "worldgen", "project_type": "mod", "header": "categories"}}
	case path == "/projects":
		var found []any
		for _, id := range list("ids") {
			found = append(found, project(id))
		}
		answer = found
	case path == "/data/a.gif":
		_, _ = w.Write([]byte("GIF89a"))
		return
	case path == "/data/a.svg":
		_, _ = w.Write([]byte("<svg></svg>"))
		return
	case path == "/project/aaaaaaaa":
		answer = project("aaaaaaaa")
	case path == "/project/aaaaaaaa/members":
		if s.unsigned {
			http.Error(w, "no members", http.StatusInternalServerError)
			return
		}
		answer = []any{map[string]any{"accepted": true, "user": map[string]any{"username": "ann"}}}
	case strings.HasPrefix(path, "/version/"):
		i := slices.IndexFunc(s.releases, func(v siteVersion) bool { return path == "/version/"+v.id })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		answer = s.releases[i].json()
	case strings.HasSuffix(path, ".mrpack"):
		i := slices.IndexFunc(s.releases, func(v siteVersion) bool { return strings.HasSuffix(v.url(), path) })
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(s.releases[i].archive()))
		return
	case strings.HasPrefix(path, "/project/"):
		if !slices.ContainsFunc(s.releases, func(v siteVersion) bool { return strings.Contains(path, v.project) }) {
			http.NotFound(w, r)
			return
		}
		found := []any{}
		for _, v := range s.releases {
			if strings.Contains(path, v.project) && v.fits(list("loaders"), list("game_versions"), nil) {
				found = append(found, v.json())
			}
		}
		answer = found
	default:
		answer = s.byHash(q.Hashes, func(v, newest siteVersion) siteVersion {
			if path == "/version_files" {
				return v
			}
			for _, other := range s.releases {
				if other.project == v.project && other.day > newest.day && other.fits(q.Loaders, q.Games, q.Channels) {
					newest = other
				}
			}
			return newest
		})
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (s *site) byHash(hashes []string, pick func(v, none siteVersion) siteVersion) map[string]any {
	found := map[string]any{}
	for _, v := range s.releases {
		if got := pick(v, siteVersion{}); slices.Contains(hashes, sum512(v.id)) && got.id != "" {
			found[sum512(v.id)] = got.json()
		}
	}
	return found
}

// withContent is a fixture whose server 1, Fabric 26.3, has files, with
// releases on Modrinth.
func withContent(t *testing.T, files map[string]string, releases ...siteVersion) (*fixture, *site) {
	t.Helper()
	f := withFiles(t, files)
	s := &site{releases: releases}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	f.svc.modrinth = modrinth.NewClient()
	f.svc.modrinth.API, f.svc.modrinth.Files = srv.URL, srv.URL
	return f, s
}

// installs is what the node was asked to install, as "path <- replaced".
func (f *fixture) installs(t *testing.T) []string {
	t.Helper()
	var list []string
	for _, i := range f.node.installs {
		p, err := i.Path()
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, strings.TrimSuffix(p.String()+" <- "+i.Replaces.String(), " <- "))
	}
	return list
}

const (
	projA modrinth.ID = "aaaaaaaa"
	projB modrinth.ID = "bbbbbbbb"
)

func TestContent(t *testing.T) {
	f, s := withContent(t, map[string]string{
		"mods/a.jar": "aversio1", "mods/b.jar": "bversio2", "mods/c.jar": "cversio1", "mods/d.jar": "dversio2", "mods/e.jar": "eversio1", "mods/f.jar": "fversio2",
		"mods/own.jar": "my own", "mods/notes.txt": "x", "mods/off.jar.disabled": "aversio1",
	},
		siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1}, siteVersion{id: "aversio2", project: "aaaaaaaa", day: 2},
		siteVersion{id: "aversio3", project: "aaaaaaaa", day: 3, channel: "beta"},
		siteVersion{id: "bversio2", project: "bbbbbbbb", day: 2, channel: "beta"}, siteVersion{id: "bversio1", project: "bbbbbbbb", day: 1},
		siteVersion{id: "bversio3", project: "bbbbbbbb", day: 3, channel: "beta"},
		siteVersion{id: "cversio1", project: "cccccccc", day: 1, games: "26.2"},
		siteVersion{id: "dversio2", project: "dddddddd", day: 2}, siteVersion{id: "dversio1", project: "dddddddd", day: 1},
		siteVersion{id: "eversio1", project: "eeeeeeee", day: 1}, siteVersion{id: "eversio2", project: "eeeeeeee", day: 2, channel: "beta"},
		siteVersion{id: "fversio2", project: "ffffffff", day: 2, channel: "beta"}, siteVersion{id: "fversio1", project: "ffffffff", day: 1},
	)
	list, err := f.svc.Content(t.Context(), accessActors["owner"], 1, modrinth.Mod)
	if err != nil || list.Offline {
		t.Fatalf("Content = %+v, %v", list, err)
	}
	var got []string
	for _, i := range list.Items {
		line := fmt.Sprintf("%s %s %s fits=%t update=%s", i.File, i.Project.Title, i.Version.ID, i.Fits, i.Update.ID)
		if i.Off {
			line += " off"
		}
		got = append(got, line)
	}
	want := []string{
		"a.jar AAAAAAAA aversio1 fits=true update=aversio2", // the release, not the later beta
		"b.jar BBBBBBBB bversio2 fits=true update=bversio3", // a beta moves on to betas
		"c.jar CCCCCCCC cversio1 fits=false update=",
		"d.jar DDDDDDDD dversio2 fits=true update=",
		"e.jar EEEEEEEE eversio1 fits=true update=",                        // a release does not move on to a beta
		"f.jar FFFFFFFF fversio2 fits=true update=",                        // the newest beta stays
		"off.jar.disabled AAAAAAAA aversio1 fits=true update=aversio2 off", // looked up all the same
		"own.jar   fits=false update=",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Content =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	s.down = true
	list, err = f.svc.Content(t.Context(), accessActors["owner"], 1, modrinth.Mod)
	if err != nil || !list.Offline || len(list.Items) != 8 || list.Items[0].File != "a.jar" {
		t.Errorf("with Modrinth down, Content = %+v, %v; want the files all the same", list, err)
	}
	if !strings.Contains(f.logs.String(), "502") {
		t.Errorf("the log does not say why: %s", f.logs)
	}
}

// What is switched off does nothing, so whatever needs it has to say so.
func TestContentThatNeedsWhatIsOff(t *testing.T) {
	releases := []siteVersion{
		{id: "aversio1", project: "aaaaaaaa", day: 1, needs: "bbbbbbbb", conflicts: "cccccccc"},
		{id: "bversio1", project: "bbbbbbbb", day: 1}, {id: "bversio2", project: "bbbbbbbb", day: 2},
		{id: "cversio1", project: "cccccccc", day: 1},
	}
	tests := []struct {
		name  string
		files map[string]string
		want  string // what a.jar needs that is off
	}{
		{name: "off", files: map[string]string{"mods/a.jar": "aversio1", "mods/b.jar.disabled": "bversio1"}, want: "BBBBBBBB"},
		{name: "on", files: map[string]string{"mods/a.jar": "aversio1", "mods/b.jar": "bversio1"}},
		{name: "another copy is on", files: map[string]string{"mods/a.jar": "aversio1", "mods/b.jar.disabled": "bversio1", "mods/b2.jar": "bversio2"}},
		{name: "both are off", files: map[string]string{"mods/a.jar.disabled": "aversio1", "mods/b.jar.disabled": "bversio1"}},
		{name: "only a conflict is off", files: map[string]string{"mods/a.jar": "aversio1", "mods/c.jar.disabled": "cversio1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := withContent(t, tt.files, releases...)
			list, err := f.svc.Content(t.Context(), accessActors["owner"], 1, modrinth.Mod)
			if err != nil {
				t.Fatal(err)
			}
			if got := titles(list.Items[0].NeedsOff); got != tt.want {
				t.Errorf("a.jar needs %q that is off, want %q", got, tt.want)
			}
		})
	}
}

func titles(list []modrinth.Project) string {
	var names []string
	for _, p := range list {
		names = append(names, p.Title)
	}
	return strings.Join(names, " ")
}

func TestOfferContentThatNeedsWhatIsOff(t *testing.T) {
	f, _ := withContent(t, map[string]string{"mods/b.jar.disabled": "bversio1", "mods/c.jar.disabled": "cversio1", "mods/d.jar.disabled": "dversio1"},
		siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1, needs: "bbbbbbbb", conflicts: "cccccccc"},
		siteVersion{id: "bversio1", project: "bbbbbbbb", day: 1}, siteVersion{id: "bversio2", project: "bbbbbbbb", day: 2},
		siteVersion{id: "cversio1", project: "cccccccc", day: 1}, siteVersion{id: "dversio1", project: "dddddddd", day: 1},
	)
	ctx, owner := t.Context(), accessActors["owner"]
	got, err := f.svc.OfferContent(ctx, owner, 1, modrinth.Mod, projA, "")
	if err != nil || titles(got.Off) != "BBBBBBBB" || len(got.Needs) != 0 || len(got.Conflicts) != 0 {
		t.Errorf("OfferContent = %+v, %v; want B named as off, not installed again, and no conflict with what is off", got, err)
	}
	if got, err = f.svc.OfferContent(ctx, owner, 1, modrinth.Mod, projB, ""); err != nil || got.Replaces != "b.jar.disabled" || len(got.Off) != 0 {
		t.Errorf("a version of what is off = %+v, %v; want it over the file that is off", got, err)
	}
	if err := f.svc.InstallContent(ctx, owner, 1, modrinth.Mod, projA, "aversio1"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.InstallContent(ctx, owner, 1, modrinth.Mod, projB, "bversio2"); err != nil {
		t.Fatal(err)
	}
	if got, want := f.installs(t), []string{"mods/aaaaaaaa-1.jar", "mods/bbbbbbbb-2.jar.disabled <- mods/b.jar.disabled"}; !slices.Equal(got, want) {
		t.Errorf("installed %q, want %q", got, want)
	}
}

func TestSwitchContent(t *testing.T) {
	tests := []struct {
		name  string
		kind  modrinth.Kind
		files []string
		on    bool
		want  []string // node calls
		audit string
	}{
		{name: "off", kind: modrinth.Mod, files: []string{"a.jar", "b.jar"},
			want:  []string{"move 1 mods/a.jar mods/a.jar.disabled", "move 1 mods/b.jar mods/b.jar.disabled"},
			audit: "2|content_off|mods/a.jar,2|content_off|mods/b.jar"},
		{name: "on", kind: modrinth.Mod, files: []string{"a.jar.disabled"}, on: true,
			want: []string{"move 1 mods/a.jar.disabled mods/a.jar"}, audit: "2|content_on|mods/a.jar"},
		{name: "off already", kind: modrinth.Mod, files: []string{"a.jar.disabled", "b.jar"},
			want: []string{"move 1 mods/b.jar mods/b.jar.disabled"}, audit: "2|content_off|mods/b.jar"},
		{name: "on already", kind: modrinth.Mod, files: []string{"a.jar"}, on: true},
		{name: "a data pack", kind: modrinth.DataPack, files: []string{"p.zip"},
			want: []string{"read 1 server.properties", "move 1 world/datapacks/p.zip world/datapacks/p.zip.disabled"}, audit: "2|content_off|world/datapacks/p.zip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := withContent(t, nil)
			if err := f.svc.SwitchContent(t.Context(), accessActors["owner"], 1, tt.kind, tt.files, tt.on); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(f.node.tasks, tt.want) {
				t.Errorf("node calls = %q, want %q", f.node.tasks, tt.want)
			}
			if got := scalar(t, f.db, auditRows); got != tt.audit {
				t.Errorf("audit rows = %q, want %q", got, tt.audit)
			}
		})
	}
}

func TestSwitchContentRefuses(t *testing.T) {
	f, _ := withContent(t, nil)
	ctx, owner := t.Context(), accessActors["owner"]
	for name, want := range map[string]error{
		"": nodeapi.ErrInvalidFilePath, "../a.jar": nodeapi.ErrInvalidFilePath, "notes.txt": nodeapi.ErrInvalidFilePath, "notes.txt.disabled": nodeapi.ErrInvalidFilePath,
	} {
		if err := f.svc.SwitchContent(ctx, owner, 1, modrinth.Mod, []string{"a.jar", name}, false); !errors.Is(err, want) {
			t.Errorf("SwitchContent(%q): %v, want %v", name, err, want)
		}
	}
	if err := f.svc.SwitchContent(ctx, owner, 1, modrinth.Mod, nil, false); !errors.Is(err, ErrNothingChosen) {
		t.Errorf("SwitchContent of nothing: %v, want ErrNothingChosen", err)
	}
	if len(f.node.tasks) != 0 {
		t.Errorf("node calls = %q, want none", f.node.tasks)
	}
	for _, refusal := range []error{nodeapi.ErrRunning, nodeapi.ErrFileExists} {
		f.node.taskErr = refusal
		if err := f.svc.SwitchContent(ctx, owner, 1, modrinth.Mod, []string{"a.jar"}, false); !errors.Is(err, refusal) {
			t.Errorf("the node says %v: %v", refusal, err)
		}
	}
	if got := scalar(t, f.db, auditRows); got != "" {
		t.Errorf("audit rows = %q, want none", got)
	}
}

func TestContentFolders(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		kind  modrinth.Kind
		want  string // the folder asked for
	}{
		{name: "mods", kind: modrinth.Mod, want: "mods"},
		{name: "data packs", kind: modrinth.DataPack, want: "world/datapacks"},
		{name: "data packs of a named world", files: map[string]string{"server.properties": "level-name=my world\n"}, kind: modrinth.DataPack, want: "my world/datapacks"},
		{name: "data packs of an unnamed world", files: map[string]string{"server.properties": "level-name=\n"}, kind: modrinth.DataPack, want: "world/datapacks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := withContent(t, tt.files)
			if list, err := f.svc.Content(t.Context(), CLI, 1, tt.kind); err != nil || len(list.Items) != 0 {
				t.Errorf("Content = %+v, %v; want none", list, err)
			}
			if want := "sums 1 " + tt.want; !slices.Contains(f.node.tasks, want) {
				t.Errorf("node calls = %q, want %q", f.node.tasks, want)
			}
		})
	}
	f, _ := withContent(t, map[string]string{"server.properties": "level-name=../../etc\n"})
	if _, err := f.svc.Content(t.Context(), CLI, 1, modrinth.DataPack); !errors.Is(err, nodeapi.ErrInvalidFilePath) {
		t.Errorf("a world outside the server: %v, want ErrInvalidFilePath", err)
	}
	if _, err := f.svc.Content(t.Context(), CLI, 1, modrinth.Plugin); !errors.Is(err, modrinth.ErrUnknownKind) {
		t.Errorf("plugins on Fabric: %v, want ErrUnknownKind", err)
	}
	if _, err := f.svc.Content(t.Context(), CLI, 1, modrinth.ResourcePack); !errors.Is(err, modrinth.ErrUnknownKind) {
		t.Errorf("resource packs in a folder: %v, want ErrUnknownKind", err)
	}
}

func TestFindContent(t *testing.T) {
	f, s := withContent(t, nil)
	got, err := f.svc.FindContent(t.Context(), accessActors["owner"], 1, modrinth.Mod, ContentSearch{Words: "sodium", Categories: []modrinth.Category{"worldgen"}, Sort: modrinth.SortNewest, Page: 3})
	if err != nil || got.Total != 41 || len(got.Projects) != 1 || got.Projects[0].ID != projA {
		t.Errorf("FindContent = %+v, %v", got, err)
	}
	if len(s.searched) != 1 || !strings.Contains(s.searched[0], "offset=40") || !strings.Contains(s.searched[0], "versions%3A26.3") {
		t.Errorf("Modrinth was asked %q, want page 3 for 26.3", s.searched)
	}
	if !strings.Contains(s.searched[0], "categories%3Aworldgen") || len(got.Groups) != 1 || !slices.Equal(got.Groups[0].Categories, []modrinth.Category{"worldgen"}) {
		t.Errorf("Modrinth was asked %q, and the categories are %v; want worldgen in both", s.searched, got.Groups)
	}
	if !strings.Contains(s.searched[0], "index=newest") {
		t.Errorf("Modrinth was asked %q, want the newest first", s.searched)
	}
	if _, err := f.svc.FindContent(t.Context(), CLI, 1, modrinth.Mod, ContentSearch{}); err != nil || !strings.Contains(s.searched[1], "offset=0") {
		t.Errorf("page 0: %v, asked %q; want the first", err, s.searched)
	}
	s.down = true
	if _, err := f.svc.FindContent(t.Context(), CLI, 1, modrinth.Mod, ContentSearch{Page: 1}); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}

func TestFindContentWithoutCategories(t *testing.T) {
	f, s := withContent(t, nil)
	s.untagged = true
	got, err := f.svc.FindContent(t.Context(), CLI, 1, modrinth.Mod, ContentSearch{})
	if err != nil || len(got.Projects) != 1 || len(got.Groups) != 0 || !strings.Contains(f.logs.String(), "500") {
		t.Errorf("FindContent = %+v, %v, logs %s; want what was found, and why there are no categories in the log", got, err, f.logs)
	}
}

func TestOfferContent(t *testing.T) {
	f, _ := withContent(t, map[string]string{"mods/a.jar": "aversio1", "mods/c.jar": "cversio1"},
		siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1},
		siteVersion{id: "aversio2", project: "aaaaaaaa", day: 2, needs: "bbbbbbbb", conflicts: "cccccccc"},
		siteVersion{id: "aversio3", project: "aaaaaaaa", day: 3, channel: "beta", needs: "eeeeeeee"},
		siteVersion{id: "bversio1", project: "bbbbbbbb", day: 1},
		siteVersion{id: "cversio1", project: "cccccccc", day: 1},
		siteVersion{id: "eversio1", project: "eeeeeeee", day: 1, channel: "alpha"},
	)
	ctx, owner := t.Context(), accessActors["owner"]
	got, err := f.svc.OfferContent(ctx, owner, 1, modrinth.Mod, projA, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project.Title != "AAAAAAAA" || got.Version.ID != "aversio2" || len(got.Versions) != 3 || got.Replaces != "a.jar" {
		t.Errorf("OfferContent = %+v, want the newest release over a.jar", got)
	}
	if len(got.Needs) != 1 || got.Needs[0].Project.Title != "BBBBBBBB" || got.Needs[0].Version.ID != "bversio1" {
		t.Errorf("it needs %+v, want B", got.Needs)
	}
	if c := titles(got.Conflicts); c != "CCCCCCCC" || len(got.Missing) != 0 {
		t.Errorf("conflicts %q, missing %+v; want C and nothing", c, got.Missing)
	}

	if got, err = f.svc.OfferContent(ctx, owner, 1, modrinth.Mod, projA, "aversio3"); err != nil || got.Version.ID != "aversio3" || len(got.Needs) != 1 {
		t.Errorf("the beta that was picked = %+v, %v", got, err)
	}
	if got, err = f.svc.OfferContent(ctx, owner, 1, modrinth.Mod, "eeeeeeee", ""); err != nil || got.Version.ID != "eversio1" || len(got.Versions) != 1 {
		t.Errorf("without a release = %+v, %v; want the alpha there is", got, err)
	}
	for _, id := range []modrinth.ID{"bversio1", "gone0000"} {
		if _, err = f.svc.OfferContent(ctx, owner, 1, modrinth.Mod, projA, id); !errors.Is(err, modrinth.ErrNotFound) {
			t.Errorf("version %s of A: %v, want ErrNotFound", id, err)
		}
	}
	if len(f.node.installs) != 0 || scalar(t, f.db, auditRows) != "" {
		t.Error("an offer changed something")
	}
}

func TestInstallContent(t *testing.T) {
	releases := []siteVersion{
		{id: "aversio1", project: "aaaaaaaa", day: 1},
		{id: "aversio2", project: "aaaaaaaa", day: 2, needs: "bbbbbbbb"},
		{id: "bversio1", project: "bbbbbbbb", day: 1},
	}
	tests := []struct {
		name  string
		files map[string]string
		want  []string
		err   error
	}{
		{name: "with what it needs", want: []string{"mods/aaaaaaaa-2.jar", "mods/bbbbbbbb-1.jar"}},
		{name: "without what is there", files: map[string]string{"mods/b.jar": "bversio1"}, want: []string{"mods/aaaaaaaa-2.jar"}},
		{name: "over another version", files: map[string]string{"mods/a.jar": "aversio1", "mods/b.jar": "bversio1"}, want: []string{"mods/aaaaaaaa-2.jar <- mods/a.jar"}},
		{name: "the same again", files: map[string]string{"mods/a.jar": "aversio2"}, err: ErrInstalled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := withContent(t, tt.files, releases...)
			err := f.svc.InstallContent(t.Context(), accessActors["owner"], 1, modrinth.Mod, projA, "aversio2")
			if !errors.Is(err, tt.err) {
				t.Fatalf("InstallContent: %v, want %v", err, tt.err)
			}
			if got := f.installs(t); !slices.Equal(got, tt.want) {
				t.Errorf("installed %q, want %q", got, tt.want)
			}
			want := ""
			if tt.err == nil {
				want = "2|content_install|" + strings.Join(tt.want, ", ")
				want = strings.ReplaceAll(want, " <- ", " over ")
			}
			if got := scalar(t, f.db, auditRows); got != want {
				t.Errorf("audit rows = %q, want %q", got, want)
			}
		})
	}
}

func TestInstallContentRefuses(t *testing.T) {
	f, s := withContent(t, nil, siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1})
	ctx := t.Context()
	err := f.svc.InstallContent(ctx, CLI, 1, modrinth.Mod, "gonegone", "aversio1")
	if message, _ := Refusal(err); message != modrinth.ErrNotFound.Error() {
		t.Errorf("a project that is gone: told %q, not that it is gone", message)
	}
	if err := f.svc.InstallContent(ctx, CLI, 1, modrinth.Mod, projA, ""); !errors.Is(err, modrinth.ErrNotFound) {
		t.Errorf("no version named: %v, want ErrNotFound", err)
	}
	f.node.taskErr = nodeapi.ErrBusy
	if err := f.svc.InstallContent(ctx, CLI, 1, modrinth.Mod, projA, "aversio1"); !errors.Is(err, nodeapi.ErrBusy) {
		t.Errorf("a busy node: %v, want ErrBusy", err)
	}
	f.node.taskErr = nil
	s.down = true
	if err := f.svc.InstallContent(ctx, CLI, 1, modrinth.Mod, projA, "aversio1"); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
	if got := scalar(t, f.db, auditRows); got != "" {
		t.Errorf("audit rows = %q, want none", got)
	}
}

func TestUpdateContent(t *testing.T) {
	files := map[string]string{"mods/a.jar": "aversio1", "mods/b.jar": "bversio1", "mods/c.jar": "cversio1", "mods/f.jar.disabled": "fversio1", "mods/own.jar": "own"}
	releases := []siteVersion{
		{id: "aversio1", project: "aaaaaaaa", day: 1}, {id: "aversio2", project: "aaaaaaaa", day: 2, needs: "eeeeeeee"},
		{id: "bversio1", project: "bbbbbbbb", day: 1}, {id: "bversio2", project: "bbbbbbbb", day: 2, needs: "eeeeeeee", file: "b.jar"},
		{id: "cversio1", project: "cccccccc", day: 1}, {id: "eversio1", project: "eeeeeeee", day: 1},
		{id: "fversio1", project: "ffffffff", day: 1}, {id: "fversio2", project: "ffffffff", day: 2, needs: "eeeeeeee"},
	}
	tests := []struct {
		name string
		give []string
		want []string
		err  error
	}{
		{name: "one", give: []string{"a.jar"}, want: []string{"mods/aaaaaaaa-2.jar <- mods/a.jar", "mods/eeeeeeee-1.jar"}},
		{name: "all that have one", give: []string{"a.jar", "b.jar", "c.jar", "own.jar", "gone.jar"},
			want: []string{"mods/aaaaaaaa-2.jar <- mods/a.jar", "mods/eeeeeeee-1.jar", "mods/b.jar <- mods/b.jar"}},
		{name: "one that is off, which stays so", give: []string{"f.jar.disabled"}, want: []string{"mods/ffffffff-2.jar.disabled <- mods/f.jar.disabled", "mods/eeeeeeee-1.jar"}},
		{name: "nothing to update", give: []string{"c.jar"}, err: ErrInstalled},
		{name: "nothing chosen", err: ErrNothingChosen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := withContent(t, files, releases...)
			if err := f.svc.UpdateContent(t.Context(), accessActors["owner"], 1, modrinth.Mod, tt.give); !errors.Is(err, tt.err) {
				t.Fatalf("UpdateContent: %v, want %v", err, tt.err)
			}
			if got := f.installs(t); !slices.Equal(got, tt.want) {
				t.Errorf("installed %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRemoveContent(t *testing.T) {
	f, _ := withContent(t, nil)
	ctx, owner := t.Context(), accessActors["owner"]
	if err := f.svc.RemoveContent(ctx, owner, 1, modrinth.Mod, []string{"a.jar", "b.jar.disabled"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"remove 1 mods/a.jar", "remove 1 mods/b.jar.disabled"}; !slices.Equal(f.node.tasks, want) {
		t.Errorf("node calls = %q, want %q", f.node.tasks, want)
	}
	if got := scalar(t, f.db, auditRows); got != "2|content_remove|mods/a.jar,2|content_remove|mods/b.jar.disabled" {
		t.Errorf("audit rows = %q", got)
	}
	f.node.tasks = nil
	for name, want := range map[string]error{"": nodeapi.ErrInvalidFilePath, "../a.jar": nodeapi.ErrInvalidFilePath, "notes.txt": nodeapi.ErrInvalidFilePath} {
		if err := f.svc.RemoveContent(ctx, owner, 1, modrinth.Mod, []string{name}); !errors.Is(err, want) {
			t.Errorf("RemoveContent(%q): %v, want %v", name, err, want)
		}
	}
	if err := f.svc.RemoveContent(ctx, owner, 1, modrinth.Mod, nil); !errors.Is(err, ErrNothingChosen) {
		t.Errorf("RemoveContent of nothing: %v, want ErrNothingChosen", err)
	}
	if len(f.node.tasks) != 0 {
		t.Errorf("node calls = %q, want none", f.node.tasks)
	}
	f.node.removeErr = nodeapi.ErrRunning
	if err := f.svc.RemoveContent(ctx, owner, 1, modrinth.Mod, []string{"a.jar"}); !errors.Is(err, nodeapi.ErrRunning) {
		t.Errorf("while it runs: %v, want ErrRunning", err)
	}
}

// TestContentIsForOwners: every method, for every role, and for a server
// with a jar of its own, whose loader nobody knows.
func anImage(t *testing.T, path string) modrinth.Image {
	t.Helper()
	i, err := modrinth.ParseImage(path)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestAboutContent(t *testing.T) {
	f, s := withContent(t, nil, siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1})
	got, err := f.svc.AboutContent(t.Context(), CLI, 1, modrinth.Mod, projA)
	if err != nil || got.Title != "AAAAAAAA" || !slices.Equal(got.Authors, []string{"ann"}) {
		t.Errorf("AboutContent = %+v, %v", got, err)
	}
	const logged = "look up a project's authors"
	if strings.Contains(f.logs.String(), logged) {
		t.Errorf("logs = %q, want nothing about the authors", f.logs)
	}
	s.unsigned = true
	if got, err := f.svc.AboutContent(t.Context(), CLI, 1, modrinth.Mod, projA); err != nil || got.Title != "AAAAAAAA" || got.Authors != nil {
		t.Errorf("without its authors: %+v, %v; want the rest", got, err)
	}
	if !strings.Contains(f.logs.String(), logged) {
		t.Errorf("logs = %q, want why there are no authors", f.logs)
	}
	if _, err := f.svc.AboutContent(t.Context(), CLI, 1, modrinth.Mod, projB); !errors.Is(err, modrinth.ErrNotFound) || errors.Is(err, ErrModrinth) {
		t.Errorf("a project that is gone: %v, want ErrNotFound", err)
	}
	s.down = true
	if _, err := f.svc.AboutContent(t.Context(), CLI, 1, modrinth.Mod, projA); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}

func TestContentHistory(t *testing.T) {
	f, s := withContent(t, nil, siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1}, siteVersion{id: "aversio2", project: "aaaaaaaa", day: 2})
	got, err := f.svc.ContentHistory(t.Context(), CLI, 1, modrinth.Mod, projA)
	if err != nil || len(got) != 2 || got[0].ID != "aversio2" {
		t.Errorf("ContentHistory = %+v, %v; want both, the newest first", got, err)
	}
	s.down = true
	if _, err := f.svc.ContentHistory(t.Context(), CLI, 1, modrinth.Mod, projA); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}

func TestContentImage(t *testing.T) {
	f, s := withContent(t, nil)
	got, err := f.svc.ContentImage(t.Context(), CLI, 1, anImage(t, "/data/a.gif"))
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(got); err != nil || string(body) != "GIF89a" || got.Type != "image/gif" {
		t.Errorf("ContentImage = %q, a %s, %v", body, got.Type, err)
	}
	_ = got.Close()
	if _, err := f.svc.ContentImage(t.Context(), CLI, 1, anImage(t, "/data/a.svg")); !errors.Is(err, modrinth.ErrNoImage) || errors.Is(err, ErrModrinth) {
		t.Errorf("a drawing: %v, want ErrNoImage", err)
	}
	s.down = true
	if _, err := f.svc.ContentImage(t.Context(), CLI, 1, anImage(t, "/data/a.gif")); !errors.Is(err, ErrModrinth) {
		t.Errorf("with Modrinth down: %v, want ErrModrinth", err)
	}
}

func TestContentIsForOwners(t *testing.T) {
	f, s := withContent(t, map[string]string{"mods/a.jar": "aversio1"}, siteVersion{id: "aversio1", project: "aaaaaaaa", day: 1})
	ctx := t.Context()
	calls := map[string]func(Actor, int64) error{
		"Content": func(by Actor, id int64) error { _, err := f.svc.Content(ctx, by, id, modrinth.Mod); return err },
		"FindContent": func(by Actor, id int64) error {
			_, err := f.svc.FindContent(ctx, by, id, modrinth.Mod, ContentSearch{})
			return err
		},
		"OfferContent": func(by Actor, id int64) error {
			_, err := f.svc.OfferContent(ctx, by, id, modrinth.Mod, projA, "")
			return err
		},
		"AboutContent": func(by Actor, id int64) error {
			_, err := f.svc.AboutContent(ctx, by, id, modrinth.Mod, projA)
			return err
		},
		"ContentHistory": func(by Actor, id int64) error {
			_, err := f.svc.ContentHistory(ctx, by, id, modrinth.Mod, projA)
			return err
		},
		"ContentImage": func(by Actor, id int64) error {
			_, err := f.svc.ContentImage(ctx, by, id, anImage(t, "/data/a.gif"))
			return err
		},
		"InstallContent": func(by Actor, id int64) error {
			return f.svc.InstallContent(ctx, by, id, modrinth.Mod, projA, "aversio1")
		},
		"UpdateContent": func(by Actor, id int64) error {
			return f.svc.UpdateContent(ctx, by, id, modrinth.Mod, []string{"a.jar"})
		},
		"SwitchContent": func(by Actor, id int64) error {
			return f.svc.SwitchContent(ctx, by, id, modrinth.Mod, []string{"a.jar"}, false)
		},
		"RemoveContent": func(by Actor, id int64) error {
			return f.svc.RemoveContent(ctx, by, id, modrinth.Mod, []string{"a.jar"})
		},
	}
	for name, call := range calls {
		for role, want := range map[string]error{"viewer": ErrForbidden, "operator": ErrForbidden, "stranger": ErrNotFound} {
			if err := call(accessActors[role], 1); !errors.Is(err, want) {
				t.Errorf("%s by a %s: %v, want %v", name, role, err, want)
			}
		}
		if len(f.node.tasks) != 0 || len(s.searched) != 0 {
			t.Fatalf("%s reached the node or Modrinth for someone who may not: %q", name, f.node.tasks)
		}
	}
	for name, call := range calls {
		if err := call(CLI, 2); !errors.Is(err, ErrOwnJar) {
			t.Errorf("%s with a jar of its own: %v, want ErrOwnJar", name, err)
		}
	}
}
