package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) ModpackOf(ctx context.Context, by panel.Actor, id int64) (panel.ServerModpack, error) {
	if err := f.fileTask(ctx, by, id, "modpack"); err != nil {
		return panel.ServerModpack{}, err
	}
	return f.modpack, f.modpackErr
}

func (f *fakePanel) OfferPackUpdate(ctx context.Context, by panel.Actor, id int64, version modrinth.ID) (panel.PackUpdateOffer, error) {
	if err := f.fileTask(ctx, by, id, "offer update %s", version); err != nil {
		return panel.PackUpdateOffer{}, err
	}
	return f.packUpdate, f.updateErr
}

func (f *fakePanel) UpdatePack(ctx context.Context, by panel.Actor, id int64, version modrinth.ID, backup bool) error {
	return f.change(ctx, by, id, "update pack %s %t", version, backup)
}

const (
	packForm   = `<form id="pack-update" method="post" action="/servers/1/modpack"`
	packChange = `data-testid="update-item"`
)

// ofPack is a server made of a modpack that has a newer beta and, before
// that, a newer release.
func ofPack() *fakePanel {
	p := fabricPanel(panel.RoleOwner)
	p.servers[0].Pack = "oldpack1"
	p.modpack = panel.ServerModpack{
		Project: modrinth.Project{ID: "pppppppp", Title: "Pack <P>"}, Version: aPackVersion("oldpack1", "1.0", modrinth.Release, "26.3"),
		Newer: []modrinth.Version{aPackVersion("betapack", "3.0", modrinth.Beta, "26.4"), aPackVersion("newpack1", "2.0", modrinth.Release, "26.4")},
	}
	p.packUpdate = panel.PackUpdateOffer{
		Version: p.modpack.Newer[1], Software: loaders.Pinned{Loader: loaders.Fabric, Game: "26.4", Build: "0.20.0+1.1.1"},
		Mods: []panel.PackMod{
			{Project: modrinth.Project{ID: "aaaaaaaa", Title: "Mod <A>"}, From: aVersion("aversio1", "1.1", modrinth.Release), To: aVersion("aversio2", "1.2", modrinth.Release)},
			{Project: modrinth.Project{ID: "bbbbbbbb", Title: "Mod B"}, To: aVersion("bversio1", "5", modrinth.Release)},
			{Project: modrinth.Project{ID: "cccccccc", Title: "Mod C"}, From: aVersion("cversio1", "6", modrinth.Release)},
		},
		Misfits: []string{"Mine <M>"},
	}
	return p
}

func TestServerModpackPage(t *testing.T) {
	p := ofPack()
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack", false)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !slices.Equal(p.tasks, []string{"modpack", "offer update newpack1"}) {
		t.Fatalf("status %d, asked %q; want the newest release", rec.Code, p.tasks)
	}
	wantBody(t, body, "Pack &lt;P&gt;", `data-testid="pack-version">1.0<`, "3.0 (beta)", `<option value="newpack1" selected`,
		"Fabric 26.3 (build 0.19.5+1.1.1)", "Fabric 26.4 (build 0.20.0+1.1.1)", "Mod &lt;A&gt;", "added", "updated", "removed", "Mine &lt;M&gt;",
		packForm, `name="version" value="newpack1"`, `name="backup" value="yes" checked`,
		`href="/servers/1/content?kind=mod"`, `aria-current="page">Modpack</a>`)
	wantButtons(t, body, "Update to 2.0")
	if n := strings.Count(body, packChange); n != 3 {
		t.Errorf("%d mods change, want 3", n)
	}
	if strings.Contains(body, `data-testid="updates-running"`) {
		t.Error("a stopped server is said to run")
	}

	p = ofPack()
	p.servers[0].State = nodeapi.StateRunning
	p.packUpdate.Version, p.packUpdate.Software, p.packUpdate.Misfits, p.packUpdate.Mods = p.modpack.Newer[0], p.servers[0].Software, nil, nil
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack?version=betapack", false)
	wantBody(t, rec.Body.String(), `<option value="betapack" selected`, "may have serious bugs", `data-testid="updates-running"`, "No mod changes")
	if !slices.Contains(p.tasks, "offer update betapack") || strings.Contains(rec.Body.String(), "have no version for") {
		t.Errorf("another version: asked %q: %s", p.tasks, rec.Body)
	}

	p = ofPack()
	p.modpack.Newer = nil
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack", false)
	wantBody(t, rec.Body.String(), `data-testid="pack-current"`)
	if strings.Contains(rec.Body.String(), packForm) || len(p.tasks) != 1 {
		t.Errorf("nothing newer: asked %q: %s", p.tasks, rec.Body)
	}
}

func TestServerModpackPageUnfinished(t *testing.T) {
	p := ofPack()
	p.modpack.Newer, p.modpack.Unfinished = p.modpack.Newer[1:], true
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack", false)
	body := rec.Body.String()
	wantBody(t, body, `data-testid="pack-unfinished"`, packForm, `name="version" value="newpack1"`)
	wantButtons(t, body, "Finish the update to 2.0")
	if strings.Contains(body, `name="backup"`) || len(p.tasks) != 1 {
		t.Errorf("asked %q; want no more than to finish: %s", p.tasks, body)
	}
}

func TestServerModpackPageRefused(t *testing.T) {
	down := fmt.Errorf("%w: status 502", panel.ErrModrinth)
	p := ofPack()
	p.modpackErr = down
	rec, logs := serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack", false)
	wantBody(t, rec.Body.String(), `data-testid="pack-error"`, "read Modrinth right now")
	if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "502") || !strings.Contains(logs, "502") || strings.Contains(rec.Body.String(), `data-testid="pack-current"`) {
		t.Errorf("Modrinth down: status %d, logs %q: %s", rec.Code, logs, rec.Body)
	}

	// One version that can't be had leaves the others to pick from.
	for _, htmx := range []bool{false, true} {
		p = ofPack()
		p.updateErr = fmt.Errorf("%w: a file has no address", modrinth.ErrInvalidPack)
		rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack?version=betapack", htmx)
		wantBody(t, rec.Body.String(), `data-testid="pack-refused"`, "a file has no address", `<option value="betapack" selected`, `value="newpack1"`)
		if strings.Contains(rec.Body.String(), packForm) || (rec.Code == http.StatusOK) != htmx {
			t.Errorf("a version that can't be had, htmx %t: status %d: %s", htmx, rec.Code, rec.Body)
		}
	}

	for _, target := range []string{"/servers/1/modpack?version=a%2Fb", "/servers/1/modpack?version=" + strings.Repeat("a", 80)} {
		p = ofPack()
		if rec, _ := serveAs(bobToken, p, http.MethodGet, target, false); rec.Code != http.StatusNotFound || len(p.tasks) != 0 {
			t.Errorf("GET %s: status %d, asked %q; want 404 and nothing", target, rec.Code, p.tasks)
		}
	}
	for _, target := range []string{"/servers/1/modpack", "/servers/1/modpack/task"} {
		p = fabricPanel(panel.RoleOwner) // of no pack
		if rec, _ := serveAs(bobToken, p, http.MethodGet, target, false); rec.Code != http.StatusNotFound || len(p.tasks) != 0 {
			t.Errorf("no modpack, GET %s: status %d, asked %q; want 404 and nothing", target, rec.Code, p.tasks)
		}
	}
}

func TestModpackStatus_ByRole(t *testing.T) {
	for role, want := range map[panel.Role]int{panel.RoleOwner: http.StatusOK, panel.RoleOperator: http.StatusForbidden, panel.RoleViewer: http.StatusForbidden} {
		p := ofPack()
		p.servers[0].Role = role
		if rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack/task", true); rec.Code != want {
			t.Errorf("%s: status %d, want %d", role, rec.Code, want)
		}
	}
}

func TestUpdateModpack(t *testing.T) {
	for want, form := range map[string]url.Values{
		"update pack newpack1 true":  {"version": {"newpack1"}, "backup": {"yes"}},
		"update pack newpack1 false": {"version": {"newpack1"}},
	} {
		p := ofPack()
		rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/modpack", bobToken, form, nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/servers/1/modpack" || !slices.Equal(p.tasks, []string{want}) {
			t.Errorf("status %d to %q, asked %q; want %q", rec.Code, rec.Header().Get("Location"), p.tasks, want)
		}
	}

	p := ofPack()
	p.changeErr = panel.ErrNotStopped
	rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/modpack", bobToken, url.Values{"version": {"betapack"}}, nil)
	wantBody(t, rec.Body.String(), `data-testid="pack-error"`, panel.ErrNotStopped.Error(), `<option value="betapack" selected`, packForm)
	if rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), `value="yes" checked`) {
		t.Errorf("refused: status %d; want 409 and the backup as it was left: %s", rec.Code, rec.Body)
	}

	for _, version := range []string{"", "../"} {
		p = ofPack()
		if rec, _ := request(panelHandler(p), http.MethodPost, "/servers/1/modpack", bobToken, url.Values{"version": {version}}, nil); rec.Code != http.StatusNotFound || len(p.tasks) != 0 {
			t.Errorf("version %q: status %d, asked %q; want 404 and nothing", version, rec.Code, p.tasks)
		}
	}
}

// TestModpackPageMeanwhile: the page polls while the node works, and until
// the panel has stored what came of it.
func TestServerModpackPageMeanwhile(t *testing.T) {
	const polls = `hx-get="/servers/1/modpack/task"`
	for task, want := range map[nodeapi.Task]string{nodeapi.TaskPack: "Updating the modpack...", nodeapi.TaskNone: "Finishing the update..."} {
		p := ofPack()
		p.modpackErr, p.backups.Task = fmt.Errorf("%w", nodeapi.ErrBusy), task
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack", false)
		wantBody(t, rec.Body.String(), want, polls, `hx-disinherit="*"`) // or the poll would look for the page in its answer
		body := rec.Body.String()
		alerts := find(parse(t, strings.NewReader(body)), func(n *html.Node) bool { return attr(n, "role") == "alert" && !hasAttr(n, "hidden") })
		if rec.Code != http.StatusOK || len(alerts) != 0 || strings.Contains(body, packForm) {
			t.Errorf("task %q: status %d, %d errors shown: %s", task, rec.Code, len(alerts), body)
		}
	}

	p := ofPack()
	p.backups.Task = nodeapi.TaskPack
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack/task", true)
	wantBody(t, rec.Body.String(), "Updating the modpack...", polls)
	if rec.Header().Get("HX-Trigger") != "" {
		t.Error("the page is told of an end while the node works")
	}
	p.backups.Task, p.backups.Last = nodeapi.TaskNone, nodeapi.LastTask{Task: nodeapi.TaskPack, Failed: true}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack/task", true)
	wantBody(t, rec.Body.String(), "The last update of the modpack failed")
	if rec.Header().Get("HX-Trigger") != contentEvent {
		t.Errorf("HX-Trigger %q, want %q", rec.Header().Get("HX-Trigger"), contentEvent)
	}
	p.backups.Last.Failed = false
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/modpack", false)
	wantBody(t, rec.Body.String(), "Updated the modpack at")
}

// TestModpackLinks: only a server that is made of a modpack leads to its page.
func TestModpackLinks(t *testing.T) {
	const link, left = `href="/servers/1/modpack"`, `data-testid="pack-left-out"`
	for _, made := range []bool{true, false} {
		p := ofPack()
		if !made {
			p.servers[0].Pack = ""
		}
		for _, target := range []string{"/servers/1/content", "/servers/1/content/updates"} {
			rec, _ := serveAs(bobToken, p, http.MethodGet, target, false)
			if got := strings.Contains(rec.Body.String(), link); got != made {
				t.Errorf("of a pack %t: %s leads there: %t", made, target, got)
			}
			if got := strings.Contains(rec.Body.String(), left); got != (made && strings.HasSuffix(target, "updates")) {
				t.Errorf("of a pack %t: %s says that the pack's mods are left out: %t", made, target, got)
			}
		}
	}
}
