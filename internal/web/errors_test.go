package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// asksForPage is what Chromium accepts when it opens a page.
var asksForPage = http.Header{"Accept": {"text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"}}

// errorCase is a request that is answered with an error.
type errorCase struct {
	name       string
	panel      *fakePanel // nil for one with the server 1, which bob may view
	accounts   *fakeAccounts
	method     string // "" for GET
	path       string
	token      string // "" for bob's
	form       url.Values
	wantStatus int
	wantTitle  string // of the page
	wantText   string // what anything but a page gets
	secret     string // the cause, which only the log may have
}

const notLoggedIn = "none"

func errorCases() []errorCase {
	const notFound, forbidden, failed = "404 page not found", "forbidden", "internal error"
	return []errorCase{
		{name: "a missing server", path: "/servers/9", wantStatus: http.StatusNotFound, wantTitle: "Not found", wantText: notFound},
		{name: "no server's number", path: "/servers/x", wantStatus: http.StatusNotFound, wantTitle: "Not found", wantText: notFound},
		{name: "no such address", path: "/nope", wantStatus: http.StatusNotFound, wantTitle: "Not found", wantText: notFound},
		{name: "no such static file", path: "/static/nope.css", token: notLoggedIn, wantStatus: http.StatusNotFound, wantTitle: "Not found", wantText: notFound},
		{name: "a role too weak", path: "/servers/1/files", wantStatus: http.StatusForbidden, wantTitle: "Not allowed", wantText: forbidden},
		{name: "no admin", accounts: &fakeAccounts{adminErr: fmt.Errorf("users: %w", panel.ErrForbidden)}, path: "/admin/users",
			wantStatus: http.StatusForbidden, wantTitle: "Not allowed", wantText: forbidden},
		{name: "an address for a form", path: "/servers/1/start", wantStatus: http.StatusMethodNotAllowed, wantTitle: "Nothing to see here", wantText: "Method Not Allowed"},
		{name: "a value that no form sends", method: http.MethodPost, path: "/release-check", form: url.Values{"on": {"perhaps"}},
			wantStatus: http.StatusBadRequest, wantTitle: "Not understood", wantText: "bad form"},
		{name: "too much before the login", method: http.MethodPost, path: "/login", token: notLoggedIn, form: url.Values{"username": {strings.Repeat("a", maxLoginForm)}},
			wantStatus: http.StatusBadRequest, wantTitle: "Not understood", wantText: "bad request"},
		{name: "a failure", panel: &fakePanel{listErr: errors.New("open /secret/db")}, path: "/",
			wantStatus: http.StatusInternalServerError, wantTitle: "Something went wrong", wantText: failed, secret: "/secret/db"},
		{name: "a failure to look up the session", path: "/", token: brokenToken,
			wantStatus: http.StatusInternalServerError, wantTitle: "Something went wrong", wantText: failed, secret: "database on fire"},
		{name: "one that says itself what is wrong", panel: func() *fakePanel {
			p := contentPanel()
			p.imageErr = fmt.Errorf("%w: dial 10.0.0.9", panel.ErrModrinth)
			return p
		}(), path: "/servers/1/content/image?path=/data/a.png",
			wantStatus: http.StatusConflict, wantTitle: "That didn't work", wantText: "Could not fetch an image: can't read Modrinth right now.", secret: "10.0.0.9"},
	}
}

func (c errorCase) send(header http.Header) (rec *httptest.ResponseRecorder, body, logs string) {
	p, a, token, method := c.panel, c.accounts, c.token, c.method
	if p == nil {
		p = fabricPanel(panel.RoleViewer)
	}
	if a == nil {
		a = &fakeAccounts{}
	}
	switch token {
	case "":
		token = bobToken
	case notLoggedIn:
		token = ""
	}
	if method == "" {
		method = http.MethodGet
	}
	h := func(log *slog.Logger) http.Handler { return NewHandler(Site{Port: "8080"}, p, a, log) }
	rec, logs = request(h, method, c.path, token, c.form, header)
	return rec, rec.Body.String(), logs
}

// TestErrorPage checks that a browser that opens an address gets a page that says what is
// wrong, leads back, and has nothing of the panel around it.
func TestErrorPage(t *testing.T) {
	for _, tt := range errorCases() {
		t.Run(tt.name, func(t *testing.T) {
			rec, body, logs := tt.send(asksForPage)
			if rec.Code != tt.wantStatus || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatalf("status %d of type %q, want the page of a %d", rec.Code, rec.Header().Get("Content-Type"), tt.wantStatus)
			}
			doc := parse(t, strings.NewReader(body))
			wantAlone(t, doc, tt.wantTitle)
			if text := find(doc, func(n *html.Node) bool { return n.Data == "p" }); len(text) == 0 || spoken(text[0]) == "" {
				t.Error("nothing says what to do")
			}
			if tt.secret != "" && (strings.Contains(body, tt.secret) || !strings.Contains(logs, tt.secret)) {
				t.Errorf("the cause is for the log alone; page:\n%s\nlog:\n%s", body, logs)
			}
		})
	}
}

// wantAlone checks that doc is the error page called title, without the navigation.
func wantAlone(t *testing.T, doc *html.Node, title string) {
	t.Helper()
	for _, tag := range []struct{ name, want string }{{"title", title + " - Cobblestack"}, {"h1", title}} {
		if got := find(doc, func(n *html.Node) bool { return n.Data == tag.name }); len(got) != 1 || spoken(got[0]) != tag.want {
			t.Errorf("no single <%s> that says %q", tag.name, tag.want)
		}
	}
	if back := byTestID(doc, "error-back"); len(back) != 1 || attr(back[0], "href") != "/" {
		t.Error("no way back to the start page")
	}
	if nav := find(doc, func(n *html.Node) bool { return n.Data == "nav" || attr(n, "data-testid") == "line" }); len(nav) != 0 {
		t.Error("the navigation is there")
	}
}

// TestErrorText checks that whatever shows no page gets the error as text: htmx, which
// also accepts pages, a script's fetch and an image.
func TestErrorText(t *testing.T) {
	headers := map[string]http.Header{
		"htmx":     {"Hx-Request": {"true"}, "Accept": {"text/html, */*"}},
		"fetch":    {"Accept": {"*/*"}},
		"an image": {"Accept": {"image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8"}},
		"curl":     nil,
	}
	for who, header := range headers {
		for _, tt := range errorCases() {
			t.Run(who+"/"+tt.name, func(t *testing.T) {
				rec, body, _ := tt.send(header)
				if rec.Code != tt.wantStatus || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" || body != tt.wantText+"\n" {
					t.Errorf("status %d of type %q:\n%s\nwant %d and the text %q", rec.Code, rec.Header().Get("Content-Type"), body, tt.wantStatus, tt.wantText)
				}
			})
		}
	}
}

// TestErrorPage_NoRole checks that the page doesn't tell a server without a role for the
// user from one that isn't there.
func TestErrorPage_NoRole(t *testing.T) {
	_, hidden, _ := errorCase{panel: &fakePanel{listErr: fmt.Errorf("server 1: %w", panel.ErrNotFound)}, path: "/servers/1"}.send(asksForPage)
	_, missing, _ := errorCase{path: "/servers/9"}.send(asksForPage)
	if hidden != missing {
		t.Errorf("without a role:\n%s\nmissing:\n%s", hidden, missing)
	}
}

// TestErrorPage_Method checks that the page of a 405 still names the methods there are, as
// the text does, and that another spelling of an address is still sent to the right one.
func TestErrorPage_Method(t *testing.T) {
	rec, _, _ := errorCase{path: "/servers/1/start"}.send(asksForPage)
	if got := rec.Header().Get("Allow"); got != http.MethodPost {
		t.Errorf("Allow = %q, want POST", got)
	}
	plain, _, _ := errorCase{path: "/servers/../nope"}.send(nil)
	rec, _, _ = errorCase{path: "/servers/../nope"}.send(asksForPage)
	if got := rec.Header().Get("Location"); got != "/nope" || rec.Code != plain.Code {
		t.Errorf("status %d to %q, want %d to /nope", rec.Code, got, plain.Code)
	}
}

// TestErrorPage_Guard checks that a foreign host gets nothing of the panel.
func TestErrorPage_Guard(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "evil.example"
	req.Header = asksForPage.Clone()
	rec := httptest.NewRecorder()
	panelHandler(&fakePanel{})(slog.New(slog.DiscardHandler)).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || rec.Body.String() != "forbidden: unknown host\n" {
		t.Errorf("status %d:\n%s", rec.Code, rec.Body)
	}
}

// TestErrorPage_Broken checks that a page that can't be built isn't the reason that its
// error page can't be either: that one leaves out the navigation, which may be at fault.
func TestErrorPage_Broken(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = asksForPage.Clone()
	r = r.WithContext(templates.WithNavigation(r.Context(), templates.Navigation{Username: "bob"}))
	rec := httptest.NewRecorder()
	render(rec, r, slog.New(slog.DiscardHandler), http.StatusOK, templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, _ = io.WriteString(w, "half a page")
		return errors.New("broken")
	}))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "half a page") {
		t.Errorf("status %d:\n%s", rec.Code, rec.Body)
	}
	wantAlone(t, parse(t, rec.Body), "Something went wrong")
}
