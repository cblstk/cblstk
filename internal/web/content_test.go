package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// The fake panel's content: each call is recorded in f.tasks, reads too,
// and answers f.fileErr, or as the test has set.

func (f *fakePanel) Content(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind) (panel.ContentList, error) {
	return f.contents, f.fileTask(ctx, by, id, "content %s", k)
}

func (f *fakePanel) FindContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, s panel.ContentSearch) (panel.ContentFound, error) {
	if err := f.fileTask(ctx, by, id, "find %s %q %v %s %d", k, s.Words, s.Categories, s.Sort, s.Page); err != nil {
		return panel.ContentFound{}, err
	}
	return f.found, f.findErr
}

func (f *fakePanel) OfferContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project, version modrinth.ID) (panel.Offer, error) {
	return f.offer, f.fileTask(ctx, by, id, "offer %s %s %s", k, project, version)
}

func (f *fakePanel) AboutContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project modrinth.ID) (panel.About, error) {
	if err := f.fileTask(ctx, by, id, "about %s %s", k, project); err != nil {
		return panel.About{}, err
	}
	return f.about, f.aboutErr
}

func (f *fakePanel) ContentHistory(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project modrinth.ID) ([]modrinth.Version, error) {
	if err := f.fileTask(ctx, by, id, "history %s %s", k, project); err != nil {
		return nil, err
	}
	return f.history, f.historyErr
}

func (f *fakePanel) ContentImage(ctx context.Context, by panel.Actor, id int64, i modrinth.Image) (modrinth.Picture, error) {
	if err := f.fileTask(ctx, by, id, "image %s", i.Path()); err != nil {
		return modrinth.Picture{}, err
	}
	return f.image, f.imageErr
}

// change is fileTask for a change, which can fail while the page can be read.
func (f *fakePanel) change(ctx context.Context, by panel.Actor, id int64, format string, args ...any) error {
	if err := f.fileTask(ctx, by, id, format, args...); err != nil {
		return err
	}
	return f.changeErr
}

func (f *fakePanel) InstallContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, project, version modrinth.ID) error {
	return f.change(ctx, by, id, "install %s %s %s", k, project, version)
}

func (f *fakePanel) UpdateContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, files []string) error {
	return f.change(ctx, by, id, "update %s %q", k, files)
}

func (f *fakePanel) Updates(ctx context.Context, by panel.Actor, id int64) ([]panel.Change, error) {
	return f.updates, f.fileTask(ctx, by, id, "updates")
}

func (f *fakePanel) UpdateEverything(ctx context.Context, by panel.Actor, id int64) error {
	return f.change(ctx, by, id, "update everything")
}

func (f *fakePanel) SwitchContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, files []string, on bool) error {
	return f.change(ctx, by, id, "switch %s %q %t", k, files, on)
}

func (f *fakePanel) RemoveContent(ctx context.Context, by panel.Actor, id int64, k modrinth.Kind, files []string) error {
	return f.change(ctx, by, id, "remove %s %q", k, files)
}

func (f *fakePanel) ResourcePack(ctx context.Context, by panel.Actor, id int64) (panel.ResourcePack, error) {
	return f.pack, f.fileTask(ctx, by, id, "pack")
}

func (f *fakePanel) SetResourcePack(ctx context.Context, by panel.Actor, id int64, project, version modrinth.ID, require bool) error {
	return f.change(ctx, by, id, "set pack %s %s %t", project, version, require)
}

func (f *fakePanel) RemoveResourcePack(ctx context.Context, by panel.Actor, id int64) error {
	return f.change(ctx, by, id, "remove pack")
}

func (f *fakePanel) CheckUpgrade(ctx context.Context, by panel.Actor, id int64, game string) (panel.UpgradeCheck, error) {
	return f.check, f.fileTask(ctx, by, id, "check %s", game)
}

func aVersion(id, number string, c modrinth.Channel) modrinth.Version {
	return modrinth.Version{ID: modrinth.ID(id), Project: "aaaaaaaa", Number: number, Channel: c, Published: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
}

// contentPanel is a server with one mod to update, one that is current, and
// one nobody knows.
func contentPanel() *fakePanel {
	p := fabricPanel(panel.RoleOwner)
	p.contents.Items = []panel.Item{
		{File: "a&b.jar", Size: 2048, Project: modrinth.Project{ID: "aaaaaaaa", Title: "Mod <A>", Side: modrinth.SideBoth}, Version: aVersion("aversio1", "1.0", modrinth.Release), Fits: true, Update: aVersion("aversio2", "2.0", modrinth.Release)},
		{File: "c.jar", Size: 5, Project: modrinth.Project{ID: "cccccccc", Title: "Mod C", Side: modrinth.SideServer}, Version: aVersion("cversio1", "7", modrinth.Beta)},
		{File: "own.jar", Size: 5},
	}
	return p
}

func TestContentPage(t *testing.T) {
	p := contentPanel()
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !slices.Equal(p.tasks, []string{"content mod"}) {
		t.Fatalf("status %d, asked %q; want the mods without waiting for a search", rec.Code, p.tasks)
	}
	wantBody(t, body, `hx-get="/servers/1/content/results?kind=mod" hx-trigger="load"`)
	wantBody(t, body,
		"Mod &lt;A&gt;", `href="/servers/1/content/offer?kind=mod&amp;project=aaaaaaaa"`, "2.0 KiB", "players need it too", "server only", "7 (beta)",
		`name="file" value="a&amp;b.jar"`, `name="kind" value="mod"`, `href="/servers/1/content?kind=datapack"`, `href="/servers/1/content?kind=resourcepack"`,
		`action="/servers/1/content/update"`, `formaction="/servers/1/content/remove"`, "Update all mods (1)",
	)
	for what, want := range map[string]int{"content-item": 3, "content-update": 1, "content-misfit": 1, "content-unknown": 1, "content-running": 0, "content-result": 0, "content-task": 0} {
		if got := strings.Count(body, `data-testid="`+what+`"`); got != want {
			t.Errorf("%d %s, want %d", got, what, want)
		}
	}

	p.contents.Offline, p.servers[0].State = true, nodeapi.StateRunning
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod", false)
	body = rec.Body.String()
	wantBody(t, body, `data-testid="content-offline"`, `data-testid="content-running"`)
	if strings.Contains(body, `data-testid="content-misfit"`) || strings.Contains(body, `data-testid="content-unknown"`) {
		t.Error("with Modrinth down, the page claims to know what fits")
	}

	p = fabricPanel(panel.RoleOwner)
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=datapack", false)
	wantBody(t, rec.Body.String(), `data-testid="no-content"`)
	if strings.Contains(rec.Body.String(), `content/remove`) {
		t.Error("removing is offered with nothing there")
	}
	wantBody(t, rec.Body.String(), `<a href="/servers/1/content?kind=datapack" aria-current="page">Data packs</a>`, `<a href="/servers/1/content?kind=mod">Mods</a>`)

	p = contentPanel()
	p.contents.Items = p.contents.Items[1:]
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	if list := buttons(t, rec.Body.String()); slices.ContainsFunc(list, func(name string) bool { return strings.HasPrefix(name, "Update") }) {
		t.Errorf("updating is offered with nothing newer: %q", list)
	}
}

// bar is what stands above the list of what a server has, for what is ticked in it.
func bar(t *testing.T, body string) *html.Node {
	t.Helper()
	list := byTestID(parse(t, strings.NewReader(body)), "choices")
	if len(list) != 1 {
		t.Fatalf("%d bars for what is chosen, want 1: %s", len(list), body)
	}
	return list[0]
}

// ticked are the files whose boxes in body are ticked, of those that it lists.
func ticked(t *testing.T, body string) (on []string, all int) {
	t.Helper()
	for _, box := range find(parse(t, strings.NewReader(body)), func(n *html.Node) bool { return attr(n, "type") == "checkbox" && attr(n, "name") == "file" }) {
		all++
		if hasAttr(box, "checked") {
			on = append(on, attr(box, "value"))
		}
	}
	return on, all
}

// TestChooseAll: one box ticks them all, and comes before the list with the buttons for
// what is ticked. It is none of the files, and sends nothing itself.
func TestChooseAll(t *testing.T) {
	p := contentPanel()
	p.contents.Items[1].File, p.contents.Items[1].Off = "c.jar.disabled", true
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	choices := bar(t, rec.Body.String())
	all := find(choices, func(n *html.Node) bool { return hasAttr(n, "data-choose-all") })
	if len(all) != 1 || attr(all[0], "type") != "checkbox" || hasAttr(all[0], "name") || spoken(all[0].Parent) != "All" {
		t.Fatalf("%d boxes for all, want one called All, without a name to send", len(all))
	}
	var does []string
	for _, b := range find(choices, func(n *html.Node) bool { return n.Data == "button" }) {
		does = append(does, spoken(b))
	}
	if want := []string{"Update", "Switch off", "Switch on", "Remove them"}; !slices.Equal(does, want) {
		t.Errorf("the bar has the buttons %q, want %q", does, want)
	}
	form := choices.Parent
	if form.Data != "form" || !hasAttr(form, "data-choose") || len(find(form, func(n *html.Node) bool { return attr(n, "name") == "file" })) != 3 {
		t.Errorf("the bar is in <%s>, want the form with the three files", form.Data)
	}

	p.contents.Items = nil
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	if strings.Contains(rec.Body.String(), `data-testid="choices"`) {
		t.Error("with nothing there, there is something to choose")
	}
}

// TestChosenStaysChosen: a change that is refused leaves the boxes as they were, and only
// that does.
func TestChosenStaysChosen(t *testing.T) {
	form := url.Values{"kind": {"mod"}, "file": {"own.jar", "a&b.jar", "gone.jar"}, "to": {"off"}}
	for _, path := range []string{"update", "switch", "remove"} {
		for err, want := range map[error][]string{nodeapi.ErrRunning: {"a&b.jar", "own.jar"}, nil: nil} {
			p := contentPanel()
			p.changeErr = err
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/content/"+path, bobToken, form, nil)
			if on, all := ticked(t, rec.Body.String()); !slices.Equal(on, want) || all != 3 {
				t.Errorf("%s, then %v: %q of %d are ticked, want %q of 3", path, err, on, all, want)
			}
		}
	}
	rec, _ := serveAs(bobToken, contentPanel(), http.MethodGet, "/servers/1/content?file=own.jar", false)
	if on, _ := ticked(t, rec.Body.String()); on != nil {
		t.Errorf("a link ticks %q", on)
	}
}

// TestUpdateAllNamesTheKind: it leaves the other kinds alone, for which there is a page.
func TestUpdateAllNamesTheKind(t *testing.T) {
	for kind, want := range map[string]string{"mod": "Update all mods (1)", "datapack": "Update all data packs (1)"} {
		rec, _ := serveAs(bobToken, contentPanel(), http.MethodGet, "/servers/1/content?kind="+kind, false)
		wantButtons(t, rec.Body.String(), want)
		wantBody(t, rec.Body.String(), `data-testid="updates-link">All updates</a>`)
	}
}

// TestUpdatesButtonFirst: what a long list leads to is not below it.
func TestUpdatesButtonFirst(t *testing.T) {
	p := contentPanel()
	p.updates = []panel.Change{{Kind: modrinth.Mod, Project: modrinth.Project{ID: "aaaaaaaa", Title: "Mod A"}, To: aVersion("aversio2", "2.0", modrinth.Release)}}
	for path, label := range map[string]string{"/servers/1/content": "Update all mods (1)", "/servers/1/content/updates": "Update everything (1)"} {
		rec, _ := serveAs(bobToken, p, http.MethodGet, path, false)
		if body := rec.Body.String(); !strings.Contains(body, label) || strings.Index(body, label) > strings.Index(body, "<table") {
			t.Errorf("%s: %q is not above the list", path, label)
		}
	}
}

func TestContentPageShowsWhatIsOff(t *testing.T) {
	p := contentPanel()
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	body := rec.Body.String()
	wantBody(t, body, `formaction="/servers/1/content/switch" name="to" value="off"`)
	for _, not := range []string{`value="on"`, `data-testid="content-off"`, `data-testid="content-needs-off"`} {
		if strings.Contains(body, not) {
			t.Errorf("with everything on, the page has %s", not)
		}
	}

	p.contents.Items[1].File, p.contents.Items[1].Off = "c.jar.disabled", true
	p.contents.Items[0].NeedsOff = []modrinth.Project{{ID: "cccccccc", Title: "Mod <C>"}, {ID: "dddddddd", Title: "Mod D"}}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	wantBody(t, rec.Body.String(), `name="to" value="on"`, `data-testid="content-off"`, "needs Mod &lt;C&gt;, Mod D: switched off", `value="c.jar.disabled"`)

	p.contents.Items = p.contents.Items[1:2]
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	if strings.Contains(rec.Body.String(), `value="off"`) {
		t.Error("with everything off, switching off is offered")
	}

	// Off is in the name, so it is known without Modrinth.
	p.contents.Offline = true
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	wantBody(t, rec.Body.String(), `data-testid="content-off"`)
}

// TestWhatIsOffIsAGroup: what is switched off comes after all that is on, below a line that
// says so and how many there are. Without any there is no such line.
func TestWhatIsOffIsAGroup(t *testing.T) {
	for _, c := range []struct {
		name    string
		off     []int // of the three there are
		files   []string
		heading string
		below   int // how many files are in the group
	}{
		{"none", nil, []string{"a&b.jar", "c.jar", "own.jar"}, "", 0},
		{"the first", []int{0}, []string{"c.jar", "own.jar", "a&b.jar"}, "Switched off (1)", 1},
		{"two", []int{0, 1}, []string{"own.jar", "a&b.jar", "c.jar"}, "Switched off (2)", 2},
		{"all", []int{0, 1, 2}, []string{"a&b.jar", "c.jar", "own.jar"}, "Switched off (3)", 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := contentPanel()
			for _, i := range c.off {
				p.contents.Items[i].Off = true
			}
			rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
			page := parse(t, strings.NewReader(rec.Body.String()))
			isFile := func(n *html.Node) bool { return attr(n, "name") == "file" && attr(n, "type") == "checkbox" }
			var files []string
			for _, box := range find(page, isFile) {
				files = append(files, attr(box, "value"))
			}
			if !slices.Equal(files, c.files) {
				t.Errorf("the files are %q, want %q", files, c.files)
			}
			var heading string
			var below int
			for _, group := range byTestID(page, "content-off") {
				below += len(find(group, isFile))
				for _, th := range find(group, func(n *html.Node) bool { return n.Data == "th" }) {
					heading += spoken(th)
				}
			}
			if heading != c.heading || below != c.below {
				t.Errorf("%d files below %q, want %d below %q", below, heading, c.below, c.heading)
			}
		})
	}
}

func TestUpdatesPage(t *testing.T) {
	const updateAll = `<form method="post" action="/servers/1/content/updates"`
	p := fabricPanel(panel.RoleOwner)
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=datapack", false)
	wantBody(t, rec.Body.String(), `href="/servers/1/content/updates?kind=datapack"`)

	p.tasks = nil
	p.updates = []panel.Change{
		{Kind: modrinth.Mod, File: "a.jar.disabled", Project: modrinth.Project{ID: "aaaaaaaa", Title: "Mod <A>"}, From: aVersion("aversio1", "1.0", modrinth.Release), To: aVersion("aversio2", "2.0", modrinth.Beta)},
		{Kind: modrinth.Mod, Project: modrinth.Project{ID: "bbbbbbbb", Title: "Lib B"}, To: aVersion("bversio1", "0.9", modrinth.Release)},
		{Kind: modrinth.ResourcePack, Project: modrinth.Project{ID: "rrrrrrrr", Title: "Pack R"}, From: aVersion("rversio1", "5", modrinth.Release), To: aVersion("rversio2", "6", modrinth.Release)},
	}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/updates?kind=datapack", false)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !slices.Equal(p.tasks, []string{"updates"}) || strings.Count(body, `data-testid="update-item"`) != 3 {
		t.Errorf("status %d, asked %q: %s", rec.Code, p.tasks, body)
	}
	wantBody(t, body, "Mod &lt;A&gt;", "a.jar.disabled", "2.0 (beta)", "Lib B", "needed by the others", "Pack R", "Resource pack",
		updateAll, `name="kind" value="datapack"`, `href="/servers/1/content?kind=datapack"`)
	wantButtons(t, body, "Update everything (3)")
	if strings.Contains(body, `data-testid="updates-running"`) {
		t.Error("a stopped server is said to run")
	}

	p.servers[0].State = nodeapi.StateRunning
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/updates", false)
	wantBody(t, rec.Body.String(), `data-testid="updates-running"`)

	p.updates = nil
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/updates", false)
	wantBody(t, rec.Body.String(), `data-testid="no-updates"`)
	if strings.Contains(rec.Body.String(), updateAll) {
		t.Error("with nothing newer, updating is offered")
	}

	p.fileErr = fmt.Errorf("%w: status 502", panel.ErrModrinth)
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/updates", false)
	wantBody(t, rec.Body.String(), `data-testid="updates-error"`, "read Modrinth right now")
	if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "502") || !strings.Contains(logs, "502") || strings.Contains(rec.Body.String(), `data-testid="no-updates"`) {
		t.Errorf("Modrinth down: status %d, logs %q: %s", rec.Code, logs, rec.Body)
	}
}

func TestContentKinds(t *testing.T) {
	for loader, want := range map[loaders.Loader]string{loaders.Paper: "content plugin", loaders.Vanilla: "content datapack"} {
		p := fabricPanel(panel.RoleOwner)
		p.servers[0].Software.Loader = loader
		serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
		if !slices.Equal(p.tasks, []string{want}) {
			t.Errorf("%s: asked %q, want %q", loader, p.tasks, want)
		}
	}
	p := fabricPanel(panel.RoleOwner)
	p.servers[0].Software = loaders.Pinned{}
	if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false); rec.Code != http.StatusNotFound {
		t.Errorf("a jar of the server's own: status %d, want 404", rec.Code)
	}
}

func TestSearchContent(t *testing.T) {
	p := contentPanel()
	p.found.Found = modrinth.Found{Total: 45, Projects: []modrinth.Project{
		{ID: "dddddddd", Title: "<D>", Description: "does & makes", Side: modrinth.SideAny, Downloads: 1234567},
		{ID: "eeeeeeee", Title: "E", Side: modrinth.SidePlayers, Downloads: 12},
	}}
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod&q=a+%22b%22&page=2", false)
	if !slices.Contains(p.tasks, `find mod "a \"b\"" [] relevance 2`) {
		t.Errorf("asked %q", p.tasks)
	}
	wantBody(t, rec.Body.String(),
		"&lt;D&gt;", "does &amp; makes", "1.2 M downloads", "12 downloads", "Page 2 of 3",
		`href="/servers/1/content/offer?kind=mod&amp;project=dddddddd"`,
		`href="/servers/1/content?kind=mod&amp;page=1&amp;q=a+%22b%22"`, `href="/servers/1/content?kind=mod&amp;page=3&amp;q=a+%22b%22"`,
		`name="q" value="a &#34;b&#34;"`,
	)

	for page, want := range map[string]string{"": "1", "x": "1", "-3": "1", "0": "1", "99999999999999999999": "1", "500": "500", "501": "500"} {
		p := contentPanel()
		serveAs(bobToken, p, http.MethodGet, "/servers/1/content?q=&page="+page, false)
		if !slices.Contains(p.tasks, `find mod "" [] relevance `+want) {
			t.Errorf("page %q: asked %q, want page %s", page, p.tasks, want)
		}
	}

	p.found = panel.ContentFound{}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?q=x", false)
	wantBody(t, rec.Body.String(), `data-testid="no-results"`)

	p.findErr = fmt.Errorf("%w: status 502", panel.ErrModrinth)
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?q=x", false)
	wantBody(t, rec.Body.String(), "Could not search: can&#39;t read Modrinth right now.", `data-testid="results-error"`, `data-testid="content-item"`)
	if strings.Contains(rec.Body.String(), "502") || !strings.Contains(logs, "502") {
		t.Errorf("the cause belongs in the log only: %s", logs)
	}
}

// The page looks up the most popular itself, and what is searched for in it,
// and then has the address of that search.
func TestContentResults(t *testing.T) {
	p := contentPanel()
	p.found.Groups = []modrinth.CategoryGroup{
		{Name: "categories", Categories: []modrinth.Category{"game-mechanics", "worldgen"}}, {Name: "resolutions", Categories: []modrinth.Category{"8x-", "16x"}},
	}
	p.found.Projects = []modrinth.Project{{ID: "dddddddd", Title: "D"}}
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/results?kind=mod", true)
	body := rec.Body.String()
	if !slices.Equal(p.tasks, []string{`find mod "" [] relevance 1`}) || rec.Header().Get("HX-Replace-Url") != "" || strings.Contains(body, "<title>") {
		t.Errorf("asked %q, headers %v; want the first page of everything, as a part of a page: %s", p.tasks, rec.Header(), body)
	}
	wantBody(t, body, "Most popular", ">D</a>", "Category", "Resolution", `>Any</option>`, `<option value="game-mechanics">Game mechanics</option>`,
		`<option value="worldgen">World generation</option>`, `<option value="8x-">8x or lower</option>`, `<option value="16x">16x</option>`)
	if strings.Count(body, " selected") != 1 || !strings.Contains(body, `<option value="relevance" selected>Relevance</option>`) {
		t.Errorf("want relevance chosen and no category: %s", body)
	}

	p.tasks, p.found.Total = nil, 45
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/results?kind=mod&q=ore&category=worldgen&category=&category=16x&page=2", true)
	if !slices.Equal(p.tasks, []string{`find mod "ore" [worldgen 16x] relevance 2`}) {
		t.Errorf("asked %q", p.tasks)
	}
	if got, want := rec.Header().Get("HX-Replace-Url"), "/servers/1/content?category=worldgen&category=16x&kind=mod&page=2&q=ore"; got != want {
		t.Errorf("the page's address becomes %q, want %q", got, want)
	}
	wantBody(t, rec.Body.String(), "Results", `<option value="worldgen" selected>`, `<option value="16x" selected>`,
		`href="/servers/1/content?category=worldgen&amp;category=16x&amp;kind=mod&amp;page=3&amp;q=ore"`,
		`hx-get="/servers/1/content/results?category=worldgen&amp;category=16x&amp;kind=mod&amp;page=1&amp;q=ore"`)

	if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/results?"+strings.Repeat("category=a&", maxCategories), true); rec.Code != http.StatusOK {
		t.Errorf("%d categories: status %d, want 200", maxCategories, rec.Code)
	}

	p.findErr = fmt.Errorf("%w: status 502", panel.ErrModrinth)
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/results?kind=mod", true)
	wantBody(t, rec.Body.String(), `id="content-results"`, `data-testid="results-error"`)
	if rec.Code != http.StatusOK || !strings.Contains(logs, "502") {
		t.Errorf("Modrinth down: status %d, logs %q; want 200, or htmx would drop it", rec.Code, logs)
	}
}

func TestSortContent(t *testing.T) {
	project := modrinth.Project{
		ID: "dddddddd", Title: "D", Downloads: 12, Followers: 3456,
		Created: time.Date(2025, 2, 1, 23, 0, 0, 0, time.FixedZone("", -3600*5)), Updated: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC),
	}
	tests := []struct {
		sort, asked, title string
		shown              string // besides the downloads
		address            string // what the sort adds to the page's
	}{
		{sort: "", asked: "relevance", title: "Most popular"},
		{sort: "relevance", asked: "relevance", title: "Most popular"},
		{sort: "downloads", asked: "downloads", title: "Most downloaded", address: "&sort=downloads"},
		{sort: "follows", asked: "follows", title: "Most followed", shown: "- 3.5 k followers", address: "&sort=follows"},
		{sort: "newest", asked: "newest", title: "Newest", shown: "- created 2025-02-02", address: "&sort=newest"},
		{sort: "updated", asked: "updated", title: "Recently updated", shown: "- updated 2026-12-17", address: "&sort=updated"},
	}
	for _, tt := range tests {
		p := contentPanel()
		p.found.Found = modrinth.Found{Total: 45, Projects: []modrinth.Project{project}}
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/results?kind=mod&q=&page=2&sort="+tt.sort, true)
		body := rec.Body.String()
		if want := `find mod "" [] ` + tt.asked + " 2"; !slices.Equal(p.tasks, []string{want}) {
			t.Errorf("sort=%s: asked %q, want %q", tt.sort, p.tasks, want)
		}
		wantBody(t, body, ">"+tt.title+"</h3>", "12 downloads", `<option value="`+tt.asked+`" selected>`, `name="sort"`,
			`/servers/1/content?kind=mod&amp;page=3&amp;q=`+strings.ReplaceAll(tt.address, "&", "&amp;")+`"`,
			`/servers/1/content/results?kind=mod&amp;page=1&amp;q=`+strings.ReplaceAll(tt.address, "&", "&amp;")+`"`)
		for _, other := range []string{"followers", "created 2", "updated 2"} {
			if got := strings.Contains(body, other); got != strings.Contains(tt.shown, other) {
				t.Errorf("sort=%s: a result says %q is %t", tt.sort, other, got)
			}
		}
		wantBody(t, body, tt.shown)
		if got, want := rec.Header().Get("HX-Replace-Url"), "/servers/1/content?kind=mod&page=2&q="+tt.address; got != want {
			t.Errorf("sort=%s: the page's address becomes %q, want %q", tt.sort, got, want)
		}
	}

	p := contentPanel()
	p.found.Projects = []modrinth.Project{{ID: "dddddddd", Title: "D"}}
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?q=ore&sort=newest", false)
	wantBody(t, rec.Body.String(), ">Results</h3>", `<option value="newest" selected>Newest</option>`)
	if strings.Contains(rec.Body.String(), "created 0001") {
		t.Error("a project without a date is from the year 1")
	}
}

func TestResultPages(t *testing.T) {
	tests := []struct {
		total, page         int
		label, older, newer string // "" for none
	}{
		{total: 0, page: 1},
		{total: 20, page: 1},
		{total: 21, page: 1, label: "Page 1 of 2", newer: "2"},
		{total: 40, page: 2, label: "Page 2 of 2", older: "1"},
		{total: 60, page: 2, label: "Page 2 of 3", older: "1", newer: "3"},
		{total: 20 * maxResultPage * 2, page: maxResultPage, label: "Page 500 of 500", older: "499"},
	}
	for _, tt := range tests {
		a := contentAsk{srv: panel.Server{ID: 1}, kind: modrinth.Mod, form: url.Values{"q": {"a"}, "page": {strconv.Itoa(tt.page)}}}
		link := func(page string) templates.PageLink {
			if page == "" {
				return templates.PageLink{}
			}
			return templates.PageLink{URL: "/servers/1/content?kind=mod&page=" + page + "&q=a", Part: "/servers/1/content/results?kind=mod&page=" + page + "&q=a"}
		}
		got := resultsView(a, modrinth.SortRelevance, panel.ContentFound{Found: modrinth.Found{Total: tt.total}})
		if got.Page != tt.label || got.Older != link(tt.older) || got.Newer != link(tt.newer) {
			t.Errorf("page %d of %d results = %+v, want %+v", tt.page, tt.total, got, tt)
		}
	}
}

func TestCount(t *testing.T) {
	for give, want := range map[int]string{0: "0", 999: "999", 1000: "1.0 k", 279449: "279.4 k", 1000000: "1.0 M"} {
		if got := count(give); got != want {
			t.Errorf("count(%d) = %q, want %q", give, got, want)
		}
	}
}

func TestOfferPage(t *testing.T) {
	offer := panel.Offer{
		Project:  modrinth.Project{ID: "aaaaaaaa", Title: "Mod A", Description: "does & makes", Side: modrinth.SideBoth},
		Versions: []modrinth.Version{aVersion("aversio3", "3.0", modrinth.Beta), aVersion("aversio2", "2.0", modrinth.Release)},
		Version:  aVersion("aversio2", "2.0", modrinth.Release), Installed: aVersion("aversio1", "1.0", modrinth.Release), Replaces: "a.jar",
		Needs:     []panel.Need{{Project: modrinth.Project{ID: "bbbbbbbb", Title: "Lib B"}, Version: aVersion("bversio1", "0.9", modrinth.Release)}},
		Missing:   []modrinth.Project{{ID: "mmmmmmmm", Title: "Gone M"}},
		Conflicts: []modrinth.Project{{ID: "xxxxxxxx", Title: "Foe X"}},
	}
	p := fabricPanel(panel.RoleOwner)
	p.offer = offer
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/offer?kind=mod&project=aaaaaaaa&version=aversio2", false)
	if rec.Code != http.StatusOK || !slices.Equal(p.tasks, []string{"offer mod aaaaaaaa aversio2", "about mod aaaaaaaa"}) {
		t.Fatalf("status %d, asked %q", rec.Code, p.tasks)
	}
	wantBody(t, rec.Body.String(),
		"does &amp; makes", "players need it too", `<option value="aversio3">3.0 (beta)</option>`, `<option value="aversio2" selected>2.0</option>`,
		"Lib B", "0.9", "Gone M", "Foe X", "a.jar", `data-testid="offer-needs"`, `data-testid="offer-missing"`, `data-testid="offer-conflicts"`,
		`hx-get="/servers/1/content/offer"`, `hx-trigger="change, submit"`,
		`action="/servers/1/content/install"`, `name="project" value="aaaaaaaa"`, `name="version" value="aversio2"`,
	)
	wantButtons(t, rec.Body.String(), "Replace 1.0 with 2.0", "Show this version")

	p.offer.Off = []modrinth.Project{{ID: "oooooooo", Title: "Lib <O>"}}
	p.offer.Replaces = "a.jar.disabled"
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/offer?kind=mod&project=aaaaaaaa&version=aversio2", false)
	wantBody(t, rec.Body.String(), `data-testid="offer-off"`, "Lib &lt;O&gt;", "It stays switched off.")

	const install = `data-testid="offer-install"`
	tests := []struct {
		name  string
		spoil func(*panel.Offer)
		want  string
	}{
		{name: "nothing fits", spoil: func(o *panel.Offer) { o.Version, o.Versions = modrinth.Version{}, nil }, want: `data-testid="offer-nothing"`},
		{name: "installed", spoil: func(o *panel.Offer) { o.Installed = o.Version }, want: `data-testid="offer-installed"`},
	}
	for _, tt := range tests {
		p.offer = offer
		tt.spoil(&p.offer)
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/offer?kind=mod&project=aaaaaaaa", false)
		wantBody(t, rec.Body.String(), tt.want)
		if strings.Contains(rec.Body.String(), install) {
			t.Errorf("%s: installing is offered", tt.name)
		}
	}

	// What is not finished is said before the button that installs it.
	alpha, beta := aVersion("bversio1", "0.9", modrinth.Alpha), aVersion("aversio3", "3.0", modrinth.Beta)
	const unfinished = `data-testid="offer-unfinished"`
	for _, tt := range []struct {
		name  string
		spoil func(*panel.Offer)
		want  []string // none for no warning
	}{
		{name: "a release"},
		{name: "a beta that was picked", spoil: func(o *panel.Offer) { o.Version = beta }, want: []string{"Its author calls this version a beta. It may have serious bugs: back the server up first."}},
		{name: "only betas", spoil: func(o *panel.Offer) { o.Version, o.Versions = beta, []modrinth.Version{beta} }, want: []string{"It has no finished release for Fabric 26.3 yet: its author calls this version a beta."}},
		{name: "a beta brought along", spoil: func(o *panel.Offer) { o.Needs[0].Version = alpha }, want: []string{"back the server up first", "It brings along what is not finished: Lib B 0.9 (alpha)."}},
	} {
		p.offer = offer
		p.offer.Needs = slices.Clone(offer.Needs)
		if tt.spoil != nil {
			tt.spoil(&p.offer)
		}
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content/offer?kind=mod&project=aaaaaaaa", false)
		before, _, offered := strings.Cut(rec.Body.String(), install)
		if got := strings.Contains(before, unfinished); !offered || got != (len(tt.want) > 0) {
			t.Errorf("%s: a warning before the button: %v, installing offered: %v", tt.name, got, offered)
		}
		wantBody(t, rec.Body.String(), tt.want...)
		wantButtons(t, rec.Body.String(), "Replace 1.0 with "+versionLabel(p.offer.Version))
	}

	p.offer = offer
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/offer?kind=resourcepack&project=aaaaaaaa", false)
	wantBody(t, rec.Body.String(), `name="require" value="yes"`, install)

	p.fileErr = fmt.Errorf("versions: %w", modrinth.ErrNotFound)
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/offer?kind=mod&project=aaaaaaaa", false)
	if rec.Code != http.StatusNotFound {
		t.Errorf("a project that is gone: status %d, want 404", rec.Code)
	}
}

func TestChangeContent(t *testing.T) {
	kind := func(k string, more url.Values) url.Values {
		form := url.Values{"kind": {k}}
		for key, v := range more {
			form[key] = v
		}
		return form
	}
	chosen := url.Values{"project": {"aaaaaaaa"}, "version": {"aversio2"}}
	tests := []struct {
		name, path, want, notice string
		form                     url.Values
	}{
		{name: "install", path: "install", form: kind("mod", chosen), want: "install mod aaaaaaaa aversio2", notice: "Installing"},
		{name: "a pack", path: "install", form: kind("resourcepack", chosen), want: "set pack aaaaaaaa aversio2 false", notice: "next start"},
		{name: "a required pack", path: "install", form: kind("resourcepack", url.Values{"project": {"aaaaaaaa"}, "version": {"aversio2"}, "require": {"yes"}}), want: "set pack aaaaaaaa aversio2 true", notice: "next start"},
		{name: "update", path: "update", form: kind("mod", url.Values{"file": {"a.jar", "b.jar"}}), want: `update mod ["a.jar" "b.jar"]`, notice: "Updating"},
		{name: "update everything", path: "updates", form: kind("datapack", nil), want: "update everything", notice: "Updating everything."},
		{name: "switch off", path: "switch", form: kind("mod", url.Values{"file": {"a.jar", "b.jar"}, "to": {"off"}}), want: `switch mod ["a.jar" "b.jar"] false`, notice: "Switched off a.jar, b.jar."},
		{name: "switch on", path: "switch", form: kind("datapack", url.Values{"file": {"a.zip.disabled"}, "to": {"on"}}), want: `switch datapack ["a.zip.disabled"] true`, notice: "Switched on a.zip."},
		{name: "remove", path: "remove", form: kind("datapack", url.Values{"file": {"a.zip"}}), want: `remove datapack ["a.zip"]`, notice: "Removed a.zip."},
		{name: "remove the pack", path: "remove", form: kind("resourcepack", nil), want: "remove pack", notice: "next start"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fabricPanel(panel.RoleOwner)
			rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/content/"+tt.path, bobToken, tt.form, nil)
			if rec.Code != http.StatusOK || len(p.tasks) == 0 || p.tasks[0] != tt.want {
				t.Errorf("status %d, asked %q; want %q", rec.Code, p.tasks, tt.want)
			}
			wantBody(t, rec.Body.String(), `data-testid="content-notice"`, tt.notice)

			p = fabricPanel(panel.RoleOwner)
			p.changeErr = fmt.Errorf("x: %w", nodeapi.ErrRunning)
			rec, _ = request(panelHandler(p), http.MethodPost, "/servers/1/content/"+tt.path, bobToken, tt.form, nil)
			if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), `data-testid="content-notice"`) {
				t.Errorf("refused: status %d, want 409 and no notice", rec.Code)
			}
			wantBody(t, rec.Body.String(), `data-testid="content-error"`, "server is running: stop it first.")
		})
	}
}

func TestResourcePackPage(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=resourcepack", false)
	wantBody(t, rec.Body.String(), `data-testid="no-content"`)

	p.pack = panel.ResourcePack{URL: "https://example.com/p.zip", Require: true}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=resourcepack", false)
	wantBody(t, rec.Body.String(), `data-testid="pack"`, "https://example.com/p.zip", "can&#39;t join", `action="/servers/1/content/remove"`)

	p.pack.Project = modrinth.Project{ID: "aaaaaaaa", Title: "Pack A"}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=resourcepack", false)
	wantBody(t, rec.Body.String(), "Pack A", `href="/servers/1/content/offer?kind=resourcepack&amp;project=aaaaaaaa"`)
}

func TestContentTask(t *testing.T) {
	p := contentPanel()
	p.backups.Task = nodeapi.TaskContent
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod", false)
	wantBody(t, rec.Body.String(), `data-testid="content-task"`, `hx-get="/servers/1/content/task?kind=mod"`, `hx-trigger="every 2s"`, `hx-trigger="content-changed from:body"`, "Downloading from Modrinth...")

	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/task?kind=mod", true)
	if rec.Header().Get("HX-Trigger") != "" || !strings.Contains(rec.Body.String(), `data-testid="content-task"`) {
		t.Errorf("while it runs: headers %v, body %s; want the block again", rec.Header(), rec.Body)
	}
	p.backups.Task = nodeapi.TaskNone
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/task?kind=mod", true)
	if got := rec.Header().Get("HX-Trigger"); got != "content-changed" || strings.Contains(rec.Body.String(), "hx-get") {
		t.Errorf("once it ended: HX-Trigger = %q, body %s; want the list told, and no more polls", got, rec.Body)
	}

	p.backupsErr = errors.New("node is away")
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod", false)
	if rec.Code != http.StatusOK || !strings.Contains(logs, "node is away") {
		t.Errorf("no status: %d, logs %q; want the page, and why in the log", rec.Code, logs)
	}
	p.backupsErr = nil
	if _, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod", false); strings.Contains(logs, "content status") {
		t.Errorf("logs = %q with nothing wrong", logs)
	}

	p.backups.Last = nodeapi.LastTask{Task: nodeapi.TaskContent, At: time.Now(), Failed: true}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod", false)
	wantBody(t, rec.Body.String(), "The last download from Modrinth failed")
	p.backups.Last.Task = nodeapi.TaskBackup
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=mod", false)
	if strings.Contains(rec.Body.String(), "The last") {
		t.Error("the page tells of a backup")
	}
}

func TestContentRefusesBadInput(t *testing.T) {
	for _, target := range []string{
		"/servers/1/content?kind=plugin", "/servers/1/content/task?kind=x", "/servers/1/content/updates?kind=x", "/servers/1/content/offer?kind=mod",
		"/servers/1/content/results?kind=plugin", "/servers/1/content/results?category=a%22%5D", "/servers/1/content?q=&category=A",
		"/servers/1/content/results?sort=followers", "/servers/1/content?q=&sort=Newest",
		"/servers/1/content/results?category=a" + strings.Repeat("&category=b", maxCategories),
		"/servers/1/content/offer?kind=mod&project=aaaaaaaa&tab=x", "/servers/1/content/image", "/servers/1/content/image?path=/data/../a.png",
		"/servers/1/content/image?path=https://evil.example/data/a.png", "/servers/1/content/image?kind=plugin&path=/data/a.png",
		"/servers/1/content/offer?kind=mod&project=../x", "/servers/1/content/offer?kind=mod&project=aaaaaaaa&version=a%2Fb",
	} {
		p := fabricPanel(panel.RoleOwner)
		if rec, _ := serveAs(bobToken, p, http.MethodGet, target, false); rec.Code != http.StatusNotFound || len(p.tasks) != 0 {
			t.Errorf("GET %s: status %d, asked %q; want 404 and nothing", target, rec.Code, p.tasks)
		}
	}
	for path, form := range map[string]url.Values{
		"install": {"kind": {"mod"}, "project": {"aaaaaaaa"}, "version": {"../"}},
		"update":  {"kind": {"plugin"}, "file": {"a.jar"}},
		"remove":  {"file": {"a.jar"}},
		"switch":  {"kind": {"mod"}, "file": {"a.jar"}, "to": {"maybe"}},
	} {
		p := fabricPanel(panel.RoleOwner)
		if rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/content/"+path, bobToken, form, nil); rec.Code != http.StatusNotFound || len(p.tasks) != 0 {
			t.Errorf("POST %s: status %d, asked %q; want 404 and nothing", path, rec.Code, p.tasks)
		}
	}
}

func TestUpgradeCheck(t *testing.T) {
	const lazy = `hx-get="/servers/1/upgrades/check"`
	p := fabricPanel(panel.RoleOwner)
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/upgrades", true)
	wantBody(t, rec.Body.String(), lazy, `hx-trigger="load, change from:closest form"`)
	if len(p.tasks) != 0 {
		t.Errorf("the form waited for %q", p.tasks)
	}

	p.check = panel.UpgradeCheck{Misfits: []string{"Mod <A>"}, Unknown: []string{"own.jar"}}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/upgrades/check?version=26.4&loader=fabric", true)
	if !slices.Equal(p.tasks, []string{"check 26.4"}) {
		t.Errorf("asked %q", p.tasks)
	}
	wantBody(t, rec.Body.String(), lazy, `hx-trigger="change from:closest form"`, "Mod &lt;A&gt;", "own.jar", "26.4")

	// Without JavaScript the page has it at once, for the version it shows.
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/settings?upgrade=show", false)
	wantBody(t, rec.Body.String(), `data-testid="upgrade-misfit"`)
	if !slices.Contains(p.tasks[1:], "check 26.4") {
		t.Errorf("asked %q", p.tasks)
	}

	p.check = panel.UpgradeCheck{}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/upgrades/check?version=26.4", true)
	wantBody(t, rec.Body.String(), `data-testid="upgrade-fits"`)

	for version, want := range map[string]int{"": http.StatusNotFound, strings.Repeat("2", maxGame): http.StatusOK, strings.Repeat("2", maxGame+1): http.StatusNotFound} {
		if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/upgrades/check?version="+version, true); rec.Code != want {
			t.Errorf("a version of %d characters: status %d, want %d", len(version), rec.Code, want)
		}
	}

	p.fileErr = fmt.Errorf("%w: status 502", panel.ErrModrinth)
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/upgrades/check?version=26.4", true)
	wantBody(t, rec.Body.String(), `data-testid="upgrade-unchecked"`)
	if rec.Code != http.StatusOK || !strings.Contains(logs, "502") {
		t.Errorf("Modrinth down: status %d, logs %q", rec.Code, logs)
	}
	if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/settings?upgrade=show", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `data-testid="upgrade"`) {
		t.Errorf("Modrinth down blocks the upgrade form: status %d", rec.Code)
	}
}

// While the node runs a task it lists no files. The page that has just
// started one must not call that a failure.
func TestContentPageDuringATask(t *testing.T) {
	busy := fmt.Errorf("sum files: %w", nodeapi.ErrBusy)
	for _, kind := range []string{"mod", "resourcepack"} {
		p := contentPanel()
		p.backups.Task, p.fileErr = nodeapi.TaskContent, busy
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind="+kind, false)
		body := rec.Body.String()
		wantBody(t, body, `data-testid="content-task"`, `data-testid="content-later"`, `hx-trigger="content-changed from:body"`)
		if rec.Code != http.StatusOK || strings.Contains(body, `data-testid="content-error"`) || strings.Contains(body, `data-testid="no-content"`) {
			t.Errorf("%s: status %d; want 200, and neither an error nor an empty list", kind, rec.Code)
		}

		// Nothing would ever bring the list back here, so the user must know.
		p.backups.Task = nodeapi.TaskNone
		rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind="+kind, false)
		wantBody(t, rec.Body.String(), `data-testid="content-error"`)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s, busy without a task: status %d, want 409", kind, rec.Code)
		}
	}
}

func TestContentFormTooBig(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	form := url.Values{"kind": {"mod"}, "file": {strings.Repeat("x", maxContentForm)}}
	rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/content/update", bobToken, form, nil)
	if rec.Code != http.StatusBadRequest || len(p.tasks) != 0 || rec.Body.String() != "bad form\n" {
		t.Errorf("status %d, body %q, asked %q; want a bare 400 and nothing", rec.Code, rec.Body, p.tasks)
	}
}

// A role can go, and the database fail, while a page of a server is made: then
// there is no page at all.
func TestServerPageThatCannotBeMade(t *testing.T) {
	p := fabricPanel(panel.RoleOwner)
	p.sourceErr = panel.ErrForbidden
	if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/settings?upgrade=show", false); rec.Code != http.StatusForbidden || rec.Body.String() != "forbidden\n" || len(p.tasks) != 0 {
		t.Errorf("refused the upgrades: status %d, body %q, asked %q; want a bare 403", rec.Code, rec.Body, p.tasks)
	}
	a := &fakeAccounts{grantsErr: errors.New("disk on fire")}
	h := func(log *slog.Logger) http.Handler {
		return NewHandler(Site{Port: "8080"}, fabricPanel(panel.RoleOwner), a, log)
	}
	rec, logs := request(h, http.MethodGet, "/servers/1/access", bobToken, nil, nil)
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != "internal error\n" || !strings.Contains(logs, "disk on fire") {
		t.Errorf("no roles: status %d, body %q, logs %q; want a bare 500", rec.Code, rec.Body, logs)
	}
}
