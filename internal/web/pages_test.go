package web

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// everyPage are the addresses of whole pages that an admin can open on the
// panel that wholePanel returns.
var everyPage = []string{
	"/", "/servers/new", "/servers/new/modpacks", "/servers/1", "/servers/1/console", "/servers/1/backups",
	"/servers/1/settings", "/servers/1/access", "/servers/1/delete", "/servers/1/files", "/servers/1/files/edit?path=a.txt",
	"/servers/1/files/item?path=a.txt", "/servers/1/properties", "/servers/1/content", "/servers/1/content/updates",
	"/admin/users", "/admin/providers", "/admin/alerts", "/admin/offsite", "/admin/offsite/older", "/account",
}

// wholePanel has something to show on each of them.
func wholePanel() *fakePanel {
	p := offsitePanel()
	p.servers = fabricPanel("").servers
	p.contents = contentPanel().contents
	p.updates = []panel.Change{{Kind: modrinth.Mod, File: "a.jar", Project: modrinth.Project{ID: "aaaaaaaa", Title: "A"}, To: aVersion("aversio2", "2.0", modrinth.Release)}}
	p.files = nodeapi.FileList{Entries: []nodeapi.FileEntry{{Name: "a.txt", Kind: nodeapi.KindFile, Size: 5}, {Name: "sub", Kind: nodeapi.KindFolder}}}
	p.backups = nodeapi.Backups{List: []nodeapi.Backup{{Name: mustBackup("20261215T103000Z-manual"), Size: 1 << 20}}}
	return p
}

func mustBackup(name string) nodeapi.BackupName {
	n, err := nodeapi.ParseBackupName(name)
	if err != nil {
		panic(err)
	}
	return n
}

// find returns the elements in n that match.
func find(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var list []*html.Node
	for d := range n.Descendants() {
		if d.Type == html.ElementNode && match(d) {
			list = append(list, d)
		}
	}
	return list
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, name string) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == name })
}

func hasClass(n *html.Node, class string) bool {
	return strings.Contains(" "+attr(n, "class")+" ", " "+class+" ")
}

// spoken is the text of n that a screen reader reads: without the icons.
func spoken(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if attr(n, "aria-hidden") == "true" {
		return ""
	}
	var b strings.Builder
	for c := range n.ChildNodes() {
		b.WriteString(spoken(c))
	}
	return strings.TrimSpace(b.String())
}

// parse reads a page or a block as a browser without JavaScript does.
func parse(t *testing.T, body io.Reader) *html.Node {
	t.Helper()
	doc, err := html.ParseWithOptions(body, html.ParseOptionEnableScripting(false))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// rows are the rows of the lists in body: what their cells say, without the last,
// which has the buttons.
func rows(t *testing.T, body string) []string {
	t.Helper()
	var list []string
	for _, row := range find(parse(t, strings.NewReader(body)), func(n *html.Node) bool { return n.Data == "tr" }) {
		var cells []string
		for _, c := range find(row, func(n *html.Node) bool { return n.Data == "td" && !hasClass(n, "actions") }) {
			cells = append(cells, spoken(c))
		}
		list = append(list, strings.Join(cells, " "))
	}
	return list
}

// buttons are the words of the buttons in body, a page or a block, with "(off)"
// after those that can't be used.
func buttons(t *testing.T, body string) []string {
	t.Helper()
	var list []string
	doc := parse(t, strings.NewReader(body))
	for _, b := range find(doc, func(n *html.Node) bool { return n.Data == "button" }) {
		words := spoken(b)
		if slices.ContainsFunc(b.Attr, func(a html.Attribute) bool { return a.Key == "disabled" || a.Key == "aria-disabled" }) {
			words += " (off)"
		}
		list = append(list, words)
	}
	return list
}

func wantButtons(t *testing.T, body string, want ...string) {
	t.Helper()
	list := buttons(t, body)
	for _, w := range want {
		if !slices.Contains(list, w) {
			t.Errorf("no button %q, only %q", w, list)
		}
	}
}

// open reads the page at path as an admin's browser.
func open(t *testing.T, p Panel, path string) *html.Node {
	t.Helper()
	rec, _ := serve(p, http.MethodGet, path, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, rec.Code)
	}
	return parse(t, rec.Body)
}

// TestIconsHaveText checks that no icon stands alone: it is hidden from screen
// readers, and what it belongs to says the same in words. Every button has one, but
// for the server in the status line, which has the mark of its state.
func TestIconsHaveText(t *testing.T) {
	for _, path := range everyPage {
		t.Run(path, func(t *testing.T) {
			doc := open(t, wholePanel(), path)
			for _, icon := range find(doc, func(n *html.Node) bool { return hasClass(n, "icon") }) {
				if attr(icon, "aria-hidden") != "true" || spoken(icon.Parent) == "" {
					t.Errorf("an icon in <%s %v> is not hidden, or has no text beside it", icon.Parent.Data, icon.Parent.Attr)
				}
			}
			for _, b := range find(doc, func(n *html.Node) bool { return n.Data == "button" || hasClass(n, "button") }) {
				if len(find(b, func(n *html.Node) bool { return hasClass(n, "icon") })) == 0 && attr(b, "data-testid") != "line-server" {
					t.Errorf("the button %q has no icon", spoken(b))
				}
			}
		})
	}
}

// TestTablesNameTheirCells checks that each cell of a list names its column: on
// a phone a row is a block, without the table's head. Cells that speak for
// themselves, such as the buttons, have the class actions or main.
func TestTablesNameTheirCells(t *testing.T) {
	tables := 0
	for _, path := range everyPage {
		doc := open(t, wholePanel(), path)
		for _, table := range find(doc, func(n *html.Node) bool { return n.Data == "table" && hasClass(n, "list") }) {
			tables++
			for _, cell := range find(table, func(n *html.Node) bool { return n.Data == "td" }) {
				if attr(cell, "data-label") == "" && !hasClass(cell, "actions") && !hasClass(cell, "main") {
					t.Errorf("%s: the cell %q names no column", path, spoken(cell))
				}
			}
		}
	}
	if tables < 4 {
		t.Errorf("only %d lists on all the pages", tables)
	}
}

// TestFieldsAreInLabels checks that each field is the last thing in its label: the
// stylesheet draws the > before it, and the arrow of a list to pick from, on the label.
// The console's line and the editor have a look of their own, and a name.
func TestFieldsAreInLabels(t *testing.T) {
	fields := 0
	for _, path := range append([]string{"/servers/1/content/offer?kind=mod&project=aaaaaaaa", "/servers/new"}, everyPage...) {
		for _, f := range find(open(t, wholePanel(), path), func(n *html.Node) bool {
			return n.Data == "select" || n.Data == "textarea" || n.Data == "input" && attr(n, "type") != "hidden"
		}) {
			fields++
			if attr(f, "aria-label") != "" {
				continue
			}
			after := ""
			for n := f.NextSibling; n != nil; n = n.NextSibling {
				after += spoken(n)
			}
			tick := attr(f, "type") == "checkbox" || attr(f, "type") == "radio"
			if f.Parent.Data != "label" || !tick && strings.TrimSpace(after) != "" {
				t.Errorf("%s: the field %q is in <%s>, before %q", path, attr(f, "name"), f.Parent.Data, after)
			}
		}
	}
	if fields < 20 {
		t.Errorf("only %d fields on all the pages", fields)
	}
}

// TestThemeButton checks that every page, also before the login, sets the theme
// before it is painted and has the button that changes it.
func TestThemeButton(t *testing.T) {
	login, _ := serveAs("", wholePanel(), http.MethodGet, "/login", false)
	pages := map[string]*html.Node{"/login": parse(t, login.Body), "/": open(t, wholePanel(), "/"), "/servers/1": open(t, wholePanel(), "/servers/1")}
	for path, doc := range pages {
		head := find(doc, func(n *html.Node) bool { return n.Data == "head" })[0]
		scripts := find(head, func(n *html.Node) bool { return n.Data == "script" && attr(n, "src") == "/static/js/theme.js" })
		if len(scripts) != 1 || slices.ContainsFunc(scripts[0].Attr, func(a html.Attribute) bool { return a.Key == "defer" || a.Key == "async" }) {
			t.Errorf("%s: theme.js in the head %d times, or only after the page is painted", path, len(scripts))
		}
		found := find(doc, func(n *html.Node) bool {
			return n.Data == "button" && attr(n, "data-theme-button") == "" && hasClass(n, "theme")
		})
		if len(found) != 1 || attr(found[0], "type") != "button" {
			t.Errorf("%s: %d theme buttons, want one that sends no form", path, len(found))
		}
	}
}
