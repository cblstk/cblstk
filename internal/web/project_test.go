package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/markup"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func anImage(t *testing.T, path string) modrinth.Image {
	t.Helper()
	i, err := modrinth.ParseImage(path)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

const (
	offerURL = "/servers/1/content/offer?kind=mod&project=aaaaaaaa"
	iconSrc  = `src="/servers/1/content/image?path=%2Fdata%2Ficon.png"`
)

// projectPanel has a project with everything there can be.
func projectPanel(t *testing.T) *fakePanel {
	p := fabricPanel(panel.RoleOwner)
	project := modrinth.Project{ID: "aaaaaaaa", Title: "Mod <A>", Description: "does & makes", Downloads: 1234567, Icon: anImage(t, "/data/icon.png")}
	v := aVersion("aversio2", "2.0", modrinth.Release)
	p.offer = panel.Offer{Project: project, Versions: []modrinth.Version{v}, Version: v}
	p.about = panel.About{Authors: []string{"ann", "bob"}, Page: modrinth.Page{
		Project: project, Body: "It is **good**, see [the wiki](/mod/a/wiki).\n\n![shot](https://cdn.modrinth.com/data/shot.png)<script>alert(1)</script>",
		Followers: 12, Updated: time.Date(2026, 12, 17, 23, 0, 0, 0, time.FixedZone("", -3600*5)),
		License:    modrinth.License{ID: "MIT", Name: "MIT License", URL: "https://license.example/"},
		Categories: []modrinth.Category{"game-mechanics", "worldgen"}, Source: "https://code.example/a", Discord: "https://chat.example/a",
		Gallery: []modrinth.Shot{
			{Preview: anImage(t, "/data/one_350.webp"), Full: anImage(t, "/data/one.png"), Title: "One <1>", Description: "The & first"},
			{Preview: anImage(t, "/data/two.png"), Full: anImage(t, "/data/two.png")},
		},
	}}
	return p
}

func TestProjectPage(t *testing.T) {
	p := projectPanel(t)
	rec, _ := serveAs(bobToken, p, http.MethodGet, offerURL, false)
	body := rec.Body.String()
	wantBody(t, body,
		"Mod &lt;A&gt;", "does &amp; makes", iconSrc, "ann, bob", "1.2 M", "2026-12-18", "Game mechanics, World generation",
		`<a href="https://license.example/" target="_blank" rel="noopener noreferrer">MIT License</a>`,
		`<a href="https://code.example/a" target="_blank" rel="noopener noreferrer">Source code</a>`, `href="https://chat.example/a"`,
		`<p>It is <strong>good</strong>, see <a href="https://modrinth.com/mod/a/wiki" target="_blank" rel="noopener noreferrer nofollow">the wiki</a>.</p>`,
		`<img src="/servers/1/content/image?path=%2Fdata%2Fshot.png" alt="shot" loading="lazy">`,
		`<a href="/servers/1/content/offer?kind=mod&amp;project=aaaaaaaa" aria-current="page">Description</a>`,
		`href="/servers/1/content/offer?kind=mod&amp;project=aaaaaaaa&amp;tab=gallery"`, `hx-select-oob="#project-tabs"`, `data-testid="offer-install"`,
	)
	for _, no := range []string{"alert(1)", "Issues", "Wiki<", "one.png", `name="tab"`, "project-nothing", "project-error"} {
		if strings.Contains(body, no) {
			t.Errorf("the page has %q", no)
		}
	}

	p.tasks = nil
	rec, _ = serveAs(bobToken, p, http.MethodGet, offerURL+"&tab=gallery&version=aversio2", false)
	wantBody(t, rec.Body.String(),
		`<a href="/servers/1/content/image?path=%2Fdata%2Fone.png" target="_blank" rel="noopener noreferrer"><img src="/servers/1/content/image?path=%2Fdata%2Fone_350.webp" alt="One &lt;1&gt;" loading="lazy"></a>`,
		"The &amp; first", `name="tab" value="gallery"`, `href="/servers/1/content/offer?kind=mod&amp;project=aaaaaaaa&amp;tab=versions&amp;version=aversio2"`,
		`<a href="/servers/1/content/offer?kind=mod&amp;project=aaaaaaaa&amp;tab=gallery&amp;version=aversio2" aria-current="page">Gallery</a>`)
	if strings.Contains(rec.Body.String(), "project-body") || !slices.Equal(p.tasks, []string{"offer mod aaaaaaaa aversio2", "about mod aaaaaaaa"}) {
		t.Errorf("the gallery has the description too, or asked %q", p.tasks)
	}
}

func TestProjectVersions(t *testing.T) {
	p := projectPanel(t)
	one, two, three := aVersion("aversio1", "1.0", modrinth.Release), aVersion("aversio2", "2.0", modrinth.Beta), aVersion("aversio3", "3.0", modrinth.Release)
	one.Changelog, three.Changelog = strings.Repeat("a", shownNotes), "*new*"
	p.history = []modrinth.Version{three, two, one}
	rec, _ := serveAs(bobToken, p, http.MethodGet, offerURL+"&tab=versions", false)
	body := rec.Body.String()
	wantBody(t, body, "3.0", "2.0 (beta)", "2026-12-01", "<em>new</em>", "Its author says nothing about it.", "It is too long to show here.",
		`<a href="/servers/1/content/offer?kind=mod&amp;project=aaaaaaaa&amp;tab=versions&amp;version=aversio2">Choose this version</a>`)
	if strings.Contains(body, "project-more") || strings.Contains(body, "aaaaaaaaa") || strings.Count(body, `data-testid="project-version"`) != 3 {
		t.Errorf("want three versions, the last without its notes: %.3000s", body)
	}
	p.history[2].Changelog = strings.Repeat("a", shownNotes-len("*new*"))
	if rec, _ := serveAs(bobToken, p, http.MethodGet, offerURL+"&tab=versions", false); strings.Contains(rec.Body.String(), "too long") {
		t.Error("changelogs that just fit are too long")
	}

	p.history = slices.Repeat([]modrinth.Version{two}, shownVersions)
	if rec, _ := serveAs(bobToken, p, http.MethodGet, offerURL+"&tab=versions", false); strings.Contains(rec.Body.String(), "project-more") {
		t.Error("more versions than there are")
	}
	p.history = append(p.history, one)
	rec, _ = serveAs(bobToken, p, http.MethodGet, offerURL+"&tab=versions", false)
	wantBody(t, rec.Body.String(), "These are the newest 20 of 21 for this server.")
	if strings.Contains(rec.Body.String(), "version=aversio1") {
		t.Error("the one too many is there")
	}

	p.historyErr = fmt.Errorf("%w: status 502", panel.ErrModrinth)
	rec, logs := serveAs(bobToken, p, http.MethodGet, offerURL+"&tab=versions", false)
	wantBody(t, rec.Body.String(), `data-testid="project-error"`, `data-testid="offer-install"`, "ann, bob")
	if strings.Contains(rec.Body.String(), "502") || !strings.Contains(logs, "502") {
		t.Errorf("the cause belongs in the log only: %s", logs)
	}
}

// Without a page to read, what installs the project is there all the same.
func TestProjectPageWithLittleToShow(t *testing.T) {
	const nothing, failed = `data-testid="project-nothing"`, `data-testid="project-error"`
	tests := []struct {
		name, tab string
		spoil     func(*fakePanel)
		want      []string
	}{
		{name: "no description", spoil: func(p *fakePanel) { p.about.Body = "" }, want: []string{nothing, "It has no description."}},
		{name: "a description that is too long", spoil: func(p *fakePanel) { p.about.Body = strings.Repeat("a", markup.MaxBytes+1) }, want: []string{nothing, "too long to show"}},
		{name: "no gallery", tab: "gallery", spoil: func(p *fakePanel) { p.about.Gallery = nil }, want: []string{nothing, "It has no gallery."}},
		{name: "no versions", tab: "versions", spoil: func(*fakePanel) {}, want: []string{nothing, "It has no version for this server."}},
		{name: "Modrinth is down", spoil: func(p *fakePanel) { p.aboutErr = fmt.Errorf("%w: status 502", panel.ErrModrinth) }, want: []string{failed, "Could not look up its page: can&#39;t read Modrinth right now."}},
	}
	for _, tt := range tests {
		p := projectPanel(t)
		tt.spoil(p)
		rec, _ := serveAs(bobToken, p, http.MethodGet, offerURL+"&tab="+tt.tab, false)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", tt.name, rec.Code)
		}
		wantBody(t, rec.Body.String(), append(tt.want, `data-testid="offer-install"`, `data-testid="project-tabs"`)...)
	}
}

// When another version is chosen, the page only takes what installs it.
func TestChoosingAVersionReadsNoPage(t *testing.T) {
	p := projectPanel(t)
	rec, _ := request(panelHandler(p), http.MethodGet, offerURL+"&version=aversio2", bobToken, nil, http.Header{"Hx-Request": {"true"}, "Hx-Target": {"offer"}})
	wantBody(t, rec.Body.String(), `id="offer"`, `id="project-tabs"`, `tab=gallery&amp;version=aversio2`)
	if !slices.Equal(p.tasks, []string{"offer mod aaaaaaaa aversio2"}) {
		t.Errorf("asked %q", p.tasks)
	}
}

func TestIconsInLists(t *testing.T) {
	icon := anImage(t, "/data/icon.png")
	p := contentPanel()
	p.contents.Items[0].Project.Icon = icon
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/1/content", false)
	if got := strings.Count(rec.Body.String(), iconSrc); got != 1 {
		t.Errorf("%d icons in the list, want 1", got)
	}
	p.found.Projects = []modrinth.Project{{ID: "dddddddd", Title: "D", Icon: icon, Author: "<ann>"}, {ID: "eeeeeeee", Title: "E"}}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content/results?kind=mod", true)
	wantBody(t, rec.Body.String(), iconSrc, "by &lt;ann&gt;")
	if got := strings.Count(rec.Body.String(), "<img"); got != 1 || strings.Count(rec.Body.String(), ">by ") != 1 {
		t.Errorf("%d icons in the results, want 1, and one author: %s", got, rec.Body)
	}
	p.pack = panel.ResourcePack{URL: "https://cdn.modrinth.com/p.zip", Project: modrinth.Project{ID: "aaaaaaaa", Title: "Pack A", Icon: icon}}
	rec, _ = serveAs(bobToken, p, http.MethodGet, "/servers/1/content?kind=resourcepack", false)
	wantBody(t, rec.Body.String(), iconSrc)
}

func TestLabels(t *testing.T) {
	for want, names := range map[string][]string{"": nil, "a": {"a"}, "a, b, c, d, e": {"a", "b", "c", "d", "e"}, "a, b, c, d, e and 1 more": {"a", "b", "c", "d", "e", "f"}} {
		if got := authors(names); got != want {
			t.Errorf("authors(%q) = %q, want %q", names, got, want)
		}
	}
	for want, l := range map[string]modrinth.License{
		"": {}, "MIT License": {ID: "MIT", Name: "MIT License"}, "All Rights Reserved": {ID: "LicenseRef-All-Rights-Reserved"},
	} {
		if got := licence(l); got != want {
			t.Errorf("licence(%+v) = %q, want %q", l, got, want)
		}
	}
}

// TestMarkup: every kind of node is written as its element, with no space
// that its author did not write, and with all of its text escaped.
func TestMarkup(t *testing.T) {
	tests := map[string]string{
		"a<b>b</b>c<i>d</i><u>e</u><s>f</s><sup>g</sup><sub>h</sub>`i`": "<p>a<strong>b</strong>c<em>d</em><u>e</u><del>f</del><sup>g</sup><sub>h</sub><code>i</code></p>",
		"# a\n## b\n### c\n#### d":                                      "<h3>a</h3>\n<h4>b</h4>\n<h5>c</h5>\n<h6>d</h6>",
		"- a\n\n1. b":                                                   "<ul>\n<li>a</li>\n</ul>\n<ol>\n<li>b</li>\n</ol>",
		"> a\n\n---":                                                    "<blockquote>\n<p>a</p>\n</blockquote>\n<hr>",
		"```\n  a <b>\n\n\tc\n```":                                      "<pre><code>  a &lt;b&gt;\n\n\tc\n</code></pre>",
		"|a|\n|-|\n|b|":                                                 "<div class=\"wide\"><table>\n<thead>\n<tr>\n<th>a</th>\n</tr>\n</thead>\n<tbody>\n<tr>\n<td>b</td>\n</tr>\n</tbody>\n</table></div>",
		"<details><summary>a</summary>b</details>":                      "<details><summary>a</summary>b</details>",
		"<center>a<br>b</center><div>c</div>":                           "<div class=\"center\">a<br>b</div><div>c</div>",
		`<img src="https://cdn.modrinth.com/data/a.png" width="30" alt="&quot;><script>">`: `<img src="/servers/1/content/image?path=%2Fdata%2Fa.png" alt="&#34;&gt;&lt;script&gt;" width="30" loading="lazy">`,
		`<a href="https://a.example/?a=&quot;onclick=alert(1)">x</a>`:                      `<p><a href="https://a.example/?a=&#34;onclick=alert(1)" target="_blank" rel="noopener noreferrer nofollow">x</a></p>`,
		"&lt;script&gt;": "<p>&lt;script&gt;</p>",
	}
	for give, want := range tests {
		p := projectPanel(t)
		p.about.Body = give
		rec, _ := serveAs(bobToken, p, http.MethodGet, offerURL, false)
		_, got, _ := strings.Cut(rec.Body.String(), `data-testid="project-body">`)
		got, _, _ = strings.Cut(got, "</article>")
		if strings.TrimSpace(got) != want {
			t.Errorf("%q is written as\n%q, want\n%q", give, got, want)
		}
	}
}

func TestContentImage(t *testing.T) {
	const target = "/servers/1/content/image?path=/data/a+b.gif"
	p := projectPanel(t)
	closed := 0
	p.image = modrinth.NewPicture("image/gif", 6, strings.NewReader("GIF89a"), func() error { closed++; return nil })
	rec, logs := serveAs(bobToken, p, http.MethodGet, target, false)
	if rec.Code != http.StatusOK || rec.Body.String() != "GIF89a" || closed != 1 || !slices.Equal(p.tasks, []string{"image /data/a b.gif"}) || logs != "" {
		t.Errorf("status %d, %q, closed %d times, asked %q, logs %q", rec.Code, rec.Body, closed, p.tasks, logs)
	}
	for name, want := range map[string]string{
		"Content-Type": "image/gif", "Content-Length": "6", "Cache-Control": "private, max-age=86400", "X-Content-Type-Options": "nosniff",
		"Content-Security-Policy": contentSecurityPolicy,
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}

	for _, tt := range []struct {
		err    error
		status int
		logged bool
	}{
		{err: modrinth.ErrNotFound, status: http.StatusNotFound},
		{err: modrinth.ErrNoImage, status: http.StatusNotFound},
		{err: panel.ErrForbidden, status: http.StatusForbidden},
		{err: fmt.Errorf("%w: status 502", panel.ErrModrinth), status: http.StatusConflict, logged: true},
	} {
		p.imageErr = tt.err
		rec, logs := serveAs(bobToken, p, http.MethodGet, target, false)
		if rec.Code != tt.status || (logs != "") != tt.logged || strings.Contains(rec.Body.String(), "502") || rec.Header().Get("Cache-Control") != "" {
			t.Errorf("%v: status %d, %q, logs %q; want %d", tt.err, rec.Code, rec.Body, logs, tt.status)
		}
	}

	p.imageErr = nil
	p.image = modrinth.NewPicture("image/gif", 6, iotest.ErrReader(errors.New("cut off")), func() error { return nil })
	if _, logs := serveAs(bobToken, p, http.MethodGet, target, false); !strings.Contains(logs, "cut off") {
		t.Errorf("an image that is cut off: logs %q", logs)
	}
	for _, role := range []panel.Role{panel.RoleViewer, panel.RoleOperator} {
		p := fabricPanel(role)
		if rec, _ := serveAs(bobToken, p, http.MethodGet, target, false); rec.Code != http.StatusForbidden || len(p.tasks) != 0 {
			t.Errorf("a %s: status %d, asked %q; want 403 and nothing", role, rec.Code, p.tasks)
		}
	}
	if rec, _ := serve(p, http.MethodGet, target, false); rec.Code == http.StatusForbidden {
		t.Error("the admin may not see an image")
	}
}

// leavingPanel's user leaves the page while it reads an image.
type leavingPanel struct {
	*fakePanel
	leave context.CancelFunc
}

func (p leavingPanel) ContentImage(ctx context.Context, by panel.Actor, id int64, i modrinth.Image) (modrinth.Picture, error) {
	p.leave()
	return p.fakePanel.ContentImage(ctx, by, id, i)
}

// Whoever leaves a page while its images load is no failure of Modrinth's.
func TestLeavingAPageLogsNothing(t *testing.T) {
	cut := modrinth.NewPicture("image/gif", 6, iotest.ErrReader(context.Canceled), func() error { return nil })
	for name, p := range map[string]*fakePanel{
		"before the image came": {imageErr: fmt.Errorf("%w: %w", panel.ErrModrinth, context.Canceled)},
		"while it came":         {image: cut},
	} {
		all := projectPanel(t)
		all.image, all.imageErr = p.image, p.imageErr
		ctx, leave := context.WithCancel(t.Context())
		defer leave()
		var logs strings.Builder
		h := NewHandler(Site{Port: "8080"}, leavingPanel{fakePanel: all, leave: leave}, &fakeAccounts{}, slog.New(slog.NewTextHandler(&logs, nil)))
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/1/content/image?path=/data/a.gif", nil)
		req.Host = "localhost:8080"
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: bobToken})
		h.ServeHTTP(httptest.NewRecorder(), req)
		if len(all.tasks) != 1 || logs.String() != "" {
			t.Errorf("%s: asked %q, logs %q; want one image and nothing", name, all.tasks, logs.String())
		}
	}
}
