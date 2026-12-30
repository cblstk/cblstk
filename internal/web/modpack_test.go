package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakePanel) OfferPack(ctx context.Context, by panel.Actor, version modrinth.ID) (panel.PackOffer, error) {
	if err := f.fileTask(ctx, by, panel.NoServer, "offer pack %s", version); err != nil {
		return panel.PackOffer{}, err
	}
	return f.packOffer, f.packErr
}

func aPackVersion(id, number string, c modrinth.Channel, games ...string) modrinth.Version {
	v := aVersion(id, number, c)
	v.Loaders, v.Games = []string{"fabric", "quilt"}, games
	return v
}

// packPanel is a panel with a modpack on Modrinth.
func packPanel(t *testing.T) *fakePanel {
	t.Helper()
	p := demoPanel()
	project := modrinth.Project{ID: "pppppppp", Title: "Pack <P>", Description: "magic & more", Downloads: 12, Icon: anImage(t, "/data/icon.png")}
	v := aPackVersion("pversio1", "5.4", modrinth.Release, "1.21", "1.21.1")
	p.found.Found = modrinth.Found{Total: 45, Projects: []modrinth.Project{project}}
	p.offer = panel.Offer{Project: project, Version: v, Versions: []modrinth.Version{aPackVersion("pversio2", "6.0", modrinth.Beta, "26.3"), v}}
	p.history = p.offer.Versions
	p.about = panel.About{Page: modrinth.Page{Project: project, Body: "![shot](https://cdn.modrinth.com/data/shot.png)"}}
	p.packOffer = panel.PackOffer{Project: project, Version: v, Software: loaders.Pinned{Loader: loaders.Fabric, Game: "26.3", Build: "0.20.1+1"}}
	return p
}

func TestFindModpack(t *testing.T) {
	rec, _ := serve(demoPanel(), http.MethodGet, "/servers/new", false)
	wantBody(t, rec.Body.String(), `<a href="/servers/new/modpacks" data-testid="from-modpack">`)

	p := packPanel(t)
	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks", false)
	wantBody(t, rec.Body.String(), "<title>Modpacks - Cobblestack</title>", `action="/servers/new/modpacks"`, `hx-get="/servers/new/modpacks/results"`,
		`hx-get="/servers/new/modpacks/results?kind=modpack" hx-trigger="load"`)
	if len(p.tasks) != 0 {
		t.Errorf("asked %q; want the page without waiting for a search", p.tasks)
	}

	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks?q=magic&page=2", false) // without JavaScript
	wantBody(t, rec.Body.String(), "<title>", "Pack &lt;P&gt;", "magic &amp; more", "Page 2 of 3", `name="q" value="magic"`,
		`href="/servers/new/modpacks/offer?kind=modpack&amp;project=pppppppp"`, `href="/servers/new/modpacks?kind=modpack&amp;page=3&amp;q=magic"`,
		`src="/servers/new/modpacks/image?path=%2Fdata%2Ficon.png"`)

	p.tasks = nil
	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks/results?kind=modpack&q=magic&category=quests", true)
	if !slices.Equal(p.tasks, []string{`find modpack "magic" [quests] relevance 1`}) || strings.Contains(rec.Body.String(), "<title>") {
		t.Errorf("asked %q, got %s", p.tasks, rec.Body)
	}
	if got, want := rec.Header().Get("HX-Replace-Url"), "/servers/new/modpacks?category=quests&kind=modpack&page=1&q=magic"; got != want {
		t.Errorf("the page's address becomes %q, want %q", got, want)
	}

	p.found = panel.ContentFound{}
	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks/results", true)
	wantBody(t, rec.Body.String(), "Nothing here that cblstk can install.")

	p.findErr = fmt.Errorf("%w: status 502", panel.ErrModrinth)
	rec, logs := serve(p, http.MethodGet, "/servers/new/modpacks?q=x", false)
	wantBody(t, rec.Body.String(), `data-testid="results-error"`)
	if strings.Contains(rec.Body.String(), "502") || !strings.Contains(logs, "502") {
		t.Errorf("the cause belongs in the log only: %s", logs)
	}
}

func TestModpackPage(t *testing.T) {
	p := packPanel(t)
	rec, _ := serve(p, http.MethodGet, "/servers/new/modpacks/offer?project=pppppppp", false)
	wantBody(t, rec.Body.String(), "Pack &lt;P&gt;", `<a href="/servers/new">New server</a> / <a href="/servers/new/modpacks?kind=modpack" data-press="h">Modpacks</a>`,
		`<option value="pversio2">6.0 (beta) - Fabric 26.3</option>`, `<option value="pversio1" selected>5.4 - Fabric 1.21 to 1.21.1</option>`,
		`hx-get="/servers/new/modpacks/offer"`, `<img src="/servers/new/modpacks/image?path=%2Fdata%2Fshot.png"`,
		`method="get" action="/servers/new" data-testid="offer-install"`, `name="pack" value="pversio1"`)
	wantButtons(t, rec.Body.String(), "Make a server of 5.4")
	if !slices.Equal(p.tasks, []string{"offer modpack pppppppp ", "about modpack pppppppp"}) {
		t.Errorf("asked %q", p.tasks)
	}
	if strings.Contains(rec.Body.String(), "offer-unfinished") {
		t.Error("a release is called unfinished")
	}

	p.offer.Version = p.offer.Versions[0]
	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks/offer?project=pppppppp&version=pversio2&tab=versions", false)
	wantBody(t, rec.Body.String(), "Its author calls this version a beta. It may have serious bugs.", `name="pack" value="pversio2"`,
		`href="/servers/new/modpacks/offer?kind=modpack&amp;project=pppppppp&amp;tab=versions&amp;version=pversio1"`)

	p.offer.Version, p.offer.Versions = modrinth.Version{}, nil
	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks/offer?project=pppppppp", false)
	wantBody(t, rec.Body.String(), "It has nothing that cblstk can install.")
	if strings.Contains(rec.Body.String(), "offer-install") {
		t.Error("nothing to install, but it is offered")
	}

	p.fileErr = fmt.Errorf("version x: %w", modrinth.ErrNotFound)
	rec, _ = serve(p, http.MethodGet, "/servers/new/modpacks/offer?project=pppppppp", false)
	wantBody(t, rec.Body.String(), "<title>Modpacks", `data-testid="content-error"`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("a pack that is gone: status %d, want 404", rec.Code)
	}
}

func TestNewServerOfModpack(t *testing.T) {
	p := packPanel(t)
	rec, _ := serve(p, http.MethodGet, "/servers/new?pack=pversio1", false)
	body := rec.Body.String()
	wantBody(t, body, `name="pack" value="pversio1"`, "Pack &lt;P&gt; 5.4", "It runs on Fabric 26.3 (build 0.20.1+1). Needs Java 25 or newer.",
		`href="/servers/new/modpacks/offer?kind=modpack&amp;project=pppppppp&amp;version=pversio1"`, `name="port" min="1" max="65535" value="25567"`)
	for _, no := range []string{`name="loader"`, `name="version"`, "new-server-problem"} {
		if strings.Contains(body, no) {
			t.Errorf("the form has %q", no)
		}
	}

	form := createForm(url.Values{"pack": {"pversio1"}, "loader": nil, "version": nil})
	rec, _ = request(panelHandler(p), http.MethodPost, "/servers", goodToken, form, nil)
	if rec.Code != http.StatusSeeOther || len(p.created) != 1 || p.created[0].Pack != "pversio1" || p.created[0].Name != "smp2" {
		t.Errorf("status %d, created %+v", rec.Code, p.created)
	}
}

func TestNewServerOfModpackRefused(t *testing.T) {
	broken := fmt.Errorf("create: %w", fmt.Errorf("%w: file %q: it is not on Modrinth", modrinth.ErrInvalidPack, "mods/<a>.jar"))
	down := fmt.Errorf("%w: status 502", panel.ErrModrinth)
	tests := []struct {
		name      string
		createErr error // nil for the page, before anything is sent
		packErr   error
		wantCode  int
		want      []string
	}{
		{name: "a broken pack", packErr: broken, wantCode: http.StatusBadRequest, want: []string{"mods/&lt;a&gt;.jar", "it is not on Modrinth"}},
		{name: "a pack that is gone", packErr: modrinth.ErrNotFound, wantCode: http.StatusBadRequest, want: []string{"have that modpack any more"}},
		{name: "no such build", packErr: loaders.ErrNoBuild, wantCode: http.StatusBadRequest, want: []string{"no build"}},
		{name: "Modrinth down", packErr: down, wantCode: http.StatusBadGateway, want: []string{"Modrinth can&#39;t be read right now"}},
		{name: "taken name", createErr: panel.ErrNameTaken, wantCode: http.StatusConflict, want: []string{"name already taken", "It runs on Fabric 26.3", `value="smp2"`}},
		{name: "Modrinth down once it is sent", createErr: down, packErr: down, wantCode: http.StatusBadGateway, want: []string{"Modrinth can&#39;t be read right now", `value="smp2"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := packPanel(t)
			p.createErr, p.packErr = tt.createErr, tt.packErr
			method, path, form := http.MethodGet, "/servers/new?pack=pversio1", url.Values(nil)
			if tt.createErr != nil {
				method, path, form = http.MethodPost, "/servers", createForm(url.Values{"pack": {"pversio1"}})
			}
			rec, logs := request(panelHandler(p), method, path, goodToken, form, nil)
			body := rec.Body.String()
			wantBody(t, body, append(tt.want, `name="pack" value="pversio1"`)...)
			if n := strings.Count(body, `data-testid="new-server-problem"`); rec.Code != tt.wantCode || n != 1 {
				t.Errorf("status %d with %d problems, want %d with one", rec.Code, n, tt.wantCode)
			}
			if strings.Contains(body, "502") || errors.Is(tt.packErr, panel.ErrModrinth) && !strings.Contains(logs, "502") {
				t.Errorf("the cause belongs in the log only: %s", logs)
			}
		})
	}
	p := packPanel(t)
	p.packErr = errors.New("disk on fire")
	if rec, logs := serve(p, http.MethodGet, "/servers/new?pack=pversio1", false); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("a failure: status %d, %s, logs %s", rec.Code, rec.Body, logs)
	}
}

// TestModpacksAreForAdmins: anyone else gets a bare 403, and nothing is
// looked up. What is no project, version, tab or image is 404.
func TestModpacksAreForAdmins(t *testing.T) {
	for _, path := range []string{"", "?q=x", "/results", "/offer?project=pppppppp", "/image?path=%2Fdata%2Ficon.png"} {
		p := packPanel(t)
		rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/new/modpacks"+path, false)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "<") || len(p.tasks) != 0 {
			t.Errorf("%q by a user: status %d, asked %q", path, rec.Code, p.tasks)
		}
	}
	for _, path := range []string{"?q=x&category=%22", "/offer", "/offer?project=..%2Fx", "/offer?project=pppppppp&version=%22", "/offer?project=pppppppp&tab=x", "/image?path=..%2Fx", "/image"} {
		p := packPanel(t)
		rec, _ := serve(p, http.MethodGet, "/servers/new/modpacks"+path, false)
		if rec.Code != http.StatusNotFound || len(p.tasks) != 0 {
			t.Errorf("%q: status %d, asked %q; want 404", path, rec.Code, p.tasks)
		}
	}
	// A server's own content is never a modpack.
	if rec, _ := serveAs(bobToken, contentPanel(), http.MethodGet, "/servers/1/content?kind=modpack", false); rec.Code != http.StatusNotFound {
		t.Errorf("a server's modpacks: status %d, want 404", rec.Code)
	}
}
