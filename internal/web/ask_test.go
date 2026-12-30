package web

import (
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// asked are the actions that the buttons in doc post to: for each, the question that
// comes before it, "" for none.
func asked(doc *html.Node) map[string]string {
	list := map[string]string{}
	for _, b := range find(doc, func(n *html.Node) bool { return n.Data == "button" && attr(n, "type") == "submit" }) {
		to, question := attr(b, "formaction"), ""
		for up := b.Parent; up != nil; up = up.Parent {
			if up.Data == "form" && to == "" {
				to = attr(up, "action")
			}
			if attr(up, "data-testid") == "ask" {
				question = spoken(up)
			}
		}
		list[to] = question
	}
	return list
}

// TestAsksFirst checks that what takes something away is only behind a question, which
// needs no JavaScript: a <details> with the button's name as its summary.
func TestAsksFirst(t *testing.T) {
	const backup = "20261214T030000Z-auto"
	another := bob
	another.Admin = true // so that there is one who isn't asking
	for _, tt := range []struct {
		page string
		asks map[string]string // each action, and what the question has
		not  []string          // actions that don't ask
	}{
		{"/servers/2/backups", map[string]string{"/servers/2/backups/" + backup + "/delete": "backup", "/servers/2/copies/" + backup + "/delete": "copy"},
			[]string{"/servers/2/backups", "/servers/2/backups/" + backup + "/restore"}},
		{"/servers/1/content", map[string]string{"/servers/1/content/remove": "chosen"}, []string{"/servers/1/content/update", "/servers/1/content/switch"}},
		{"/servers/1/files", map[string]string{"/servers/1/files/cleanup": "for good"}, []string{"/servers/1/files/upload"}},
		{"/servers/1/access", map[string]string{"/servers/1/access/revoke": "carol"}, []string{"/servers/1/access/grant"}},
		{"/admin/users", map[string]string{"/admin/users/2/disable": "bob", "/admin/users/2/remove-admin": "bob", "/admin/users/2/reset-password": "bob", "/admin/users/3/reset-totp": "carol"},
			[]string{"/admin/users", "/admin/users/3/make-admin"}},
		{"/admin/alerts", map[string]string{"/admin/alerts/1/remove": "ops", "/admin/alerts/browsers/1/remove": "phone"}, []string{"/admin/alerts/1/test"}},
		{"/admin/offsite", map[string]string{"/admin/offsite/remove": "stay"}, []string{"/admin/offsite/change"}},
		{"/admin/offsite/older", map[string]string{"/admin/offsite/older/delete": "copy"}, []string{"/admin/offsite/older/restore"}},
		{"/admin/providers", map[string]string{"/admin/providers/1/remove": "Forgejo"}, []string{"/admin/providers/1", "/admin/providers"}},
	} {
		t.Run(tt.page, func(t *testing.T) {
			p := everythingToRemove()
			a := &fakeAccounts{grants: bobOwnsCarolViews, users: []panel.User{alice, another, carol, dave}}
			req := httptest.NewRequest(http.MethodGet, tt.page, nil)
			req.Host = "localhost:8080"
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: goodToken})
			rec := httptest.NewRecorder()
			NewHandler(Site{Port: "8080"}, p, a, slog.New(slog.NewTextHandler(io.Discard, nil))).ServeHTTP(rec, req)
			doc := parse(t, rec.Body)
			got := asked(doc)
			for to, words := range tt.asks {
				if question, there := got[to]; !there || !strings.Contains(question, words) || !strings.Contains(question, "?") {
					t.Errorf("%s: there %t, asks %q; want a question with %q", to, there, question, words)
				}
			}
			for _, to := range tt.not {
				if question, there := got[to]; !there || question != "" {
					t.Errorf("%s: there %t, asks %q; want it at once", to, there, question)
				}
			}
			for _, d := range byTestID(doc, "ask") {
				summary := find(d, func(n *html.Node) bool { return n.Data == "summary" })
				if d.Data != "details" || len(summary) != 1 || summary[0].Parent != d || slices.ContainsFunc(d.Attr, func(a html.Attribute) bool { return a.Key == "open" }) {
					t.Errorf("<%s> asks %q with %d summaries, or is open already", d.Data, spoken(d), len(summary))
				}
			}
			if t.Failed() {
				t.Logf("status %d, the page has %q", rec.Code, slices.Sorted(maps.Keys(got)))
			}
		})
	}
}

// everythingToRemove has something to take away on each page.
func everythingToRemove() *fakePanel {
	p := copiedPanel()
	p.offsite, p.older = offsitePanel().offsite, offsitePanel().older
	fabric := contentPanel()
	p.servers[0], p.contents = fabric.servers[0], fabric.contents
	p.files.Entries = []nodeapi.FileEntry{{Name: "fabric-server-26.2-6.jar", Kind: nodeapi.KindFile}}
	p.targets = []panel.AlertTarget{{ID: 1, Name: "ops"}}
	p.browsers = []panel.AlertBrowser{{ID: 1, Name: "phone"}}
	return p
}
