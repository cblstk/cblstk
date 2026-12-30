package web

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// keysOf are the keys that a page has, with what each presses: navigation.js reads the
// same attribute.
func keysOf(t *testing.T, doc *html.Node) map[string][]*html.Node {
	t.Helper()
	keys := map[string][]*html.Node{}
	for _, n := range find(doc, func(n *html.Node) bool { return attr(n, "data-press") != "" }) {
		if n.Data != "button" && n.Data != "a" {
			t.Errorf("%q is for a <%s>, which can't be pressed", attr(n, "data-press"), n.Data)
		}
		for _, key := range strings.Split(attr(n, "data-press"), ", ") {
			keys[key] = append(keys[key], n)
		}
	}
	return keys
}

// TestKeys_OnEveryPage checks the keys that don't need a server: they open the server
// list, and hide the tree or, on a phone, open it.
func TestKeys_OnEveryPage(t *testing.T) {
	for _, path := range everyPage {
		t.Run(path, func(t *testing.T) {
			keys := keysOf(t, open(t, wholePanel(), path))
			for _, key := range []string{"Space f", "Ctrl+K", "Cmd+K"} {
				if on := keys[key]; len(on) != 1 || attr(on[0], "popovertarget") != "picker" {
					t.Errorf("%s is for %d buttons, or doesn't open the server list", key, len(on))
				}
			}
			var tree []string
			for _, n := range keys["Space e"] {
				tree = append(tree, attr(n, "class"))
			}
			if !slices.Equal(tree, []string{"line-menu", "line-tree"}) {
				t.Errorf("Space e presses %q, want what shows the tree on a phone and elsewhere", tree)
			}
		})
	}
}

// TestKeysButton checks that the account folder has the button that turns the keys off.
func TestKeysButton(t *testing.T) {
	account := byTestID(open(t, wholePanel(), "/"), "account")
	found := byTestID(account[0], "keys-button")
	if len(found) != 1 || found[0].Data != "button" || attr(found[0], "type") != "button" {
		t.Fatalf("%d buttons for the keys, want one that sends no form", len(found))
	}
	if words := spoken(found[0]); !strings.Contains(words, "Keys: on") || !strings.Contains(words, "Keys: off") {
		t.Errorf("it says %q, want both words, of which the stylesheet shows one", words)
	}
}

// TestKeys_OfTheTabs checks that the g keys lead to the tabs of the server that the page is
// about, and only to those that its user may open.
func TestKeys_OfTheTabs(t *testing.T) {
	viewer := []string{"g o /servers/1", "g c /servers/1/console"}
	operator := append(slices.Clone(viewer), "g b /servers/1/backups")
	owner := append(slices.Clone(operator), "g f /servers/1/files", "g m /servers/1/content", "g s /servers/1/properties")
	for _, tt := range []struct {
		name, token, path string
		role              panel.Role
		want              []string
	}{
		{"admin", goodToken, "/servers/1", "", owner},
		{"owner", bobToken, "/servers/1/files", panel.RoleOwner, owner},
		{"operator", bobToken, "/servers/1/console", panel.RoleOperator, operator},
		{"viewer", bobToken, "/servers/1", panel.RoleViewer, viewer},
		{"no server's page", goodToken, "/account", "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := wholePanel()
			p.servers[0].Role = tt.role
			p.servers = append(p.servers, panel.Server{ID: 11, Name: "eleven", State: nodeapi.StateStopped, Role: panel.RoleOwner})
			rec, _ := serveAs(tt.token, p, http.MethodGet, tt.path, false)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s: status %d", tt.path, rec.Code)
			}
			var got []string
			for key, on := range keysOf(t, parse(t, rec.Body)) {
				if strings.HasPrefix(key, "g ") {
					for _, link := range on {
						got = append(got, key+" "+attr(link, "href"))
					}
				}
			}
			if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(tt.want))) {
				t.Errorf("keys lead to %q, want %q", got, tt.want)
			}
		})
	}
}

// TestShortcuts checks the window with the list of keys: it has every key that is on the
// page and those of the windows, the tree and the server list, each with what it does, and no other.
func TestShortcuts(t *testing.T) {
	tree := []string{"j", "k", "h", "l", "w", "W", "p", "t", "b", "<", ">", "=", "c", "q", "o", "H", "L"} // and for the windows
	overview := []string{"+", "-", "J", "K"}                                                              // for the small console
	list := []string{"Ctrl+J", "Ctrl+K", "\u2193", "\u2191", "Enter", "Escape"}
	for _, tt := range []struct {
		name, token, path string
		panel             *fakePanel
		role              panel.Role
		also              []string // the keys that are on no button or link
		wantGroups        []string
	}{
		{"admin", goodToken, "/servers/1", wholePanel(), "", slices.Concat(tree, list, overview), []string{"Everywhere", "This server", "Windows, after Space w", "In the tree", "In the server list"}},
		{"viewer", bobToken, "/servers/1/console", wholePanel(), panel.RoleViewer, append(slices.Clone(tree), list...), []string{"Everywhere", "This server", "Windows, after Space w", "In the tree", "In the server list"}},
		{"no server's page", goodToken, "/account", wholePanel(), "", append(slices.Clone(tree), list...), []string{"Everywhere", "Windows, after Space w", "In the tree", "In the server list"}},
		{"no servers", goodToken, "/account", serversInStates(0), "", tree, []string{"Everywhere", "Windows, after Space w", "In the tree"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for i := range tt.panel.servers {
				tt.panel.servers[i].Role = tt.role
			}
			rec, _ := serveAs(tt.token, tt.panel, http.MethodGet, tt.path, false)
			doc := parse(t, rec.Body)
			window := byTestID(doc, "shortcuts")
			if rec.Code != http.StatusOK || len(window) != 1 || attr(window[0], "popover") != "auto" {
				t.Fatalf("status %d, %d windows; want one that closes with Escape", rec.Code, len(window))
			}
			opens := keysOf(t, doc)["?"]
			if len(opens) != 1 || attr(opens[0], "popovertarget") != attr(window[0], "id") || spoken(opens[0]) != "Shortcuts" {
				t.Errorf("? presses %d buttons, or none that opens the window", len(opens))
			}

			want := map[string]bool{}
			for _, key := range tt.also {
				want[key] = true
			}
			for key := range keysOf(t, doc) {
				want[key] = true
			}
			got := map[string]bool{}
			for _, key := range find(window[0], func(n *html.Node) bool { return n.Data == "kbd" }) {
				got[spoken(key)] = true
			}
			if !maps.Equal(got, want) {
				t.Errorf("lists %v\nwant %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
			}
			for _, does := range find(window[0], func(n *html.Node) bool { return n.Data == "dd" }) {
				if spoken(does) == "" {
					t.Error("a key without what it does")
				}
			}
			var groups []string
			for _, title := range find(window[0], func(n *html.Node) bool { return n.Data == "h3" }) {
				groups = append(groups, spoken(title))
			}
			if !slices.Equal(groups, tt.wantGroups) {
				t.Errorf("groups %q, want %q", groups, tt.wantGroups)
			}
		})
	}
}

// TestWindows checks that what the Space w keys go to can have the focus, without being a
// stop of the Tab key: the page, and the small console on Overview.
func TestWindows(t *testing.T) {
	for _, tt := range []struct {
		path    string
		console string // the tabindex of its box
	}{
		{"/servers/1", "-1"},
		{"/servers/1/console", ""}, // there the console is the page
	} {
		doc := open(t, wholePanel(), tt.path)
		if main := find(doc, func(n *html.Node) bool { return n.Data == "main" }); len(main) != 1 || attr(main[0], "tabindex") != "-1" {
			t.Errorf("%s: %d pages, or one that can't have the focus", tt.path, len(main))
		}
		if console := byTestID(doc, "console"); len(console) != 1 || attr(console[0], "tabindex") != tt.console {
			t.Errorf("%s: %d consoles, or not the tabindex %q", tt.path, len(console), tt.console)
		}
	}
}
