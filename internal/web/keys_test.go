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
		if n.Data != "button" && n.Data != "a" && n.Data != "input" {
			t.Errorf("%q is for a <%s>, which can't be pressed or typed in", attr(n, "data-press"), n.Data)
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

// TestKeysButton checks that the Preferences folder has the button that turns the keys off.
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
	list := []string{"Ctrl+J", "Ctrl+K", "\u2193", "\u2191", "Enter", "Escape", "i", "/"}
	tree = append(tree, "Enter", "Ctrl+D", "Ctrl+U", "g g", "G") // and on the page
	for _, tt := range []struct {
		name, token, path string
		panel             *fakePanel
		role              panel.Role
		also              []string // the keys that are on no button or link
		wantGroups        []string
	}{
		{"admin", goodToken, "/servers/1", wholePanel(), "", slices.Concat(tree, list, overview), []string{"Everywhere", "This server", "On the page", "In the console", "Windows, after Space w", "In the tree", "In the server list"}},
		{"operator", bobToken, "/servers/1/console", wholePanel(), panel.RoleOperator, append(slices.Clone(tree), list...), []string{"Everywhere", "This server", "On the page", "In the console", "Windows, after Space w", "In the tree", "In the server list"}},
		{"no console on the page", goodToken, "/servers/1/backups", wholePanel(), "", append(slices.Clone(tree), list...), []string{"Everywhere", "This server", "On the page", "Windows, after Space w", "In the tree", "In the server list"}},
		{"viewer", bobToken, "/servers/1/console", wholePanel(), panel.RoleViewer, append(slices.Clone(tree), list...), []string{"Everywhere", "This server", "On the page", "Windows, after Space w", "In the tree", "In the server list"}},
		{"no server's page", goodToken, "/account", wholePanel(), "", append(slices.Clone(tree), list...), []string{"Everywhere", "On the page", "Windows, after Space w", "In the tree", "In the server list"}},
		{"no servers", goodToken, "/account", serversInStates(0), "", tree, []string{"Everywhere", "On the page", "Windows, after Space w", "In the tree"}},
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

// TestKeys_InFields checks the keys that go into a field: / into the search field of the
// page, or into the server list where the page has none, and i into the console's line.
func TestKeys_InFields(t *testing.T) {
	searches := []string{"/servers/new/modpacks", "/servers/1/content"}
	consoles := []string{"/servers/1", "/servers/1/console"}
	for _, path := range everyPage {
		keys := keysOf(t, open(t, wholePanel(), path))
		search := keys["/"]
		if len(search) == 0 || attr(search[0], "popovertarget") != "picker" {
			t.Errorf("%s: / doesn't open the server list", path)
			continue
		}
		// navigation.js takes the last one.
		if last := search[len(search)-1]; (attr(last, "type") == "search") != slices.Contains(searches, path) {
			t.Errorf("%s: / is for a <%s> of type %q", path, last.Data, attr(last, "type"))
		}
		if line := keys["i"]; (len(line) == 1 && attr(line[0], "id") == "console-command") != slices.Contains(consoles, path) {
			t.Errorf("%s: i is for %d fields, or not the console's", path, len(line))
		}
	}
}

// TestKeys_Up checks where h leads: to what the page is in, where the page links to that, and
// from a server's Overview to the start page. The other tabs have fields to fill in, which an
// h that is hit by mistake would leave.
func TestKeys_Up(t *testing.T) {
	for path, want := range map[string]string{
		"/":                                "",
		"/account":                         "",
		"/admin/users":                     "",
		"/servers/new":                     "",
		"/servers/new/modpacks":            "/servers/new",
		"/servers/1":                       "/",
		"/servers/1/console":               "",
		"/servers/1/access":                "",
		"/servers/1/files":                 "",
		"/servers/1/files?path=a":          "/servers/1/files",
		"/servers/1/files?path=a%2Fb":      "/servers/1/files?path=a",
		"/servers/1/files/edit?path=a.txt": "/servers/1/files",
		"/servers/1/files/item?path=a.txt": "/servers/1/files",
		"/servers/1/content/updates":       "/servers/1/content?kind=mod",
		"/admin/offsite/older":             "/admin/offsite",
	} {
		links := keysOf(t, open(t, wholePanel(), path))["h"]
		got := ""
		if len(links) > 0 {
			got = attr(links[len(links)-1], "href") // navigation.js takes the last one
		}
		if got != want {
			t.Errorf("%s: h leads to %q, want %q", path, got, want)
		}
	}
}

// TestRows checks that every row of every list can have the focus, without being a stop
// of the Tab key, and what l opens from there.
func TestRows(t *testing.T) {
	many := wholePanel()
	many.servers = serversInStates(30).servers
	for _, tt := range []struct {
		path  string
		panel *fakePanel
		rows  int
		opens string // by the first row, "" for nothing
		named bool   // the list refreshes itself: by a row's id htmx gives the focus back
	}{
		{"/", wholePanel(), 2, "/servers/1", true},
		{"/", many, 30, "/servers/1", true},
		{"/servers/1/files", wholePanel(), 2, "/servers/1/files/edit?path=a.txt", false},
		{"/servers/1/backups", wholePanel(), 1, "", true},
		{"/servers/1/content", wholePanel(), len(contentPanel().contents.Items), "/servers/1/content/offer?kind=mod&project=aaaaaaaa", true},
		{"/servers/1/content/updates", wholePanel(), 1, "", false},
		{"/admin/users", wholePanel(), 4, "", false},
		{"/account", wholePanel(), 0, "", false},
	} {
		doc := open(t, tt.panel, tt.path)
		rows := find(doc, func(n *html.Node) bool {
			return hasAttr(n, "data-row") || (n.Data == "tr" && n.Parent.Data == "tbody") || hasClass(n.Parent, "cards")
		})
		if len(rows) != tt.rows {
			t.Errorf("%s: %d rows, want %d", tt.path, len(rows), tt.rows)
			continue
		}
		ids := map[string]bool{}
		for _, row := range rows {
			if !hasAttr(row, "data-row") || attr(row, "tabindex") != "-1" {
				t.Errorf("%s: a row that can't have the focus", tt.path)
			}
			ids[attr(row, "id")] = true
		}
		if tt.named && (ids[""] || len(ids) != len(rows)) {
			t.Errorf("%s: %d rows have the ids %v, want one each", tt.path, len(rows), ids)
		}
		if len(rows) > 0 {
			got := ""
			if links := find(rows[0], func(n *html.Node) bool { return hasAttr(n, "data-open") }); len(links) > 0 {
				got = attr(links[0], "href")
			}
			if got != tt.opens {
				t.Errorf("%s: the first row opens %q, want %q", tt.path, got, tt.opens)
			}
		}
	}
}

// TestServerList_Focus checks that the rows of the server list can have the focus as a
// whole, for j and k after Escape has left the filter.
func TestServerList_Focus(t *testing.T) {
	list := find(open(t, wholePanel(), "/"), func(n *html.Node) bool { return attr(n, "id") == "picker-list" })
	if len(list) != 1 || attr(list[0], "tabindex") != "-1" {
		t.Errorf("%d lists, or one that can't have the focus", len(list))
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

// pressed is what key presses in doc: navigation.js takes the last one. nil without one.
func pressed(t *testing.T, doc *html.Node, key string) *html.Node {
	t.Helper()
	on := keysOf(t, doc)[key]
	if len(on) == 0 {
		return nil
	}
	return on[len(on)-1]
}

// postsTo is where the form around the submit button n goes, "" if n sends none.
func postsTo(n *html.Node) string {
	if n == nil || attr(n, "type") != "submit" {
		return ""
	}
	for up := n.Parent; up != nil; up = up.Parent {
		if up.Data == "form" && attr(up, "method") == "post" && attr(up, "hx-post") == attr(up, "action") {
			return attr(up, "action")
		}
	}
	return ""
}

// TestKeys_ForTheServer checks the keys that start, stop and back up: on every tab of a
// server, for who may do that, and only there.
func TestKeys_ForTheServer(t *testing.T) {
	keys := []string{"Space s", "Space x", "Space b"}
	for _, tt := range []struct {
		name, token string
		role        panel.Role
		paths       []string
		want        bool
	}{
		{"admin", goodToken, "", slices.DeleteFunc(slices.Clone(everyPage), func(path string) bool { return !strings.HasPrefix(path, "/servers/1") }), true},
		{"owner", bobToken, panel.RoleOwner, []string{"/servers/1", "/servers/1/files", "/servers/1/backups"}, true},
		{"operator", bobToken, panel.RoleOperator, []string{"/servers/1", "/servers/1/console", "/servers/1/backups"}, true},
		{"viewer", bobToken, panel.RoleViewer, []string{"/servers/1", "/servers/1/console"}, false},
		{"no server's page", goodToken, "", []string{"/", "/account", "/servers/new"}, false},
	} {
		for _, path := range tt.paths {
			t.Run(tt.name+" "+path, func(t *testing.T) {
				p := wholePanel()
				p.servers[0].Role = tt.role
				rec, _ := serveAs(tt.token, p, http.MethodGet, path, false)
				if rec.Code != http.StatusOK {
					t.Fatalf("status %d", rec.Code)
				}
				doc := parse(t, rec.Body)
				for _, key := range keys {
					if there := pressed(t, doc, key) != nil; there != tt.want {
						t.Errorf("%s is there: %t, want %t", key, there, tt.want)
					}
				}
				question := byTestID(doc, "stop-question")
				if !tt.want {
					if len(question) != 0 {
						t.Error("asks to stop, which this user can't do here")
					}
					return
				}
				// On its own tab the button for a backup is there to be seen.
				backUp := "/servers/1/backups?on=head"
				if path == "/servers/1/backups" {
					backUp = "/servers/1/backups"
				}
				if got := postsTo(pressed(t, doc, "Space b")); got != backUp {
					t.Errorf("Space b posts to %q, want %q", got, backUp)
				}
				if len(question) != 1 || attr(question[0], "popover") != "auto" {
					t.Fatalf("%d questions before stopping, want one that Escape closes", len(question))
				}
				yes := find(question[0], func(n *html.Node) bool { return hasAttr(n, "autofocus") })
				if len(yes) != 1 || postsTo(yes[0]) != "/servers/1/stop" || !strings.Contains(spoken(question[0]), "?") {
					t.Errorf("Enter answers %q by a form to another address, or by none", spoken(question[0]))
				}
			})
		}
	}
}

// TestKeys_ByState checks that Space s and Space x do only what the state allows, also after
// the state block was replaced, and that x never stops at once.
func TestKeys_ByState(t *testing.T) {
	for _, tt := range []struct {
		state       nodeapi.State
		start, stop bool
	}{
		{nodeapi.StateStopped, true, false},
		{nodeapi.StateSleeping, true, true},
		{nodeapi.StateStarting, false, true},
		{nodeapi.StateRunning, false, true},
		{nodeapi.StateStopping, false, false},
	} {
		for _, path := range []string{"/servers/1/settings", "/servers/1/console", "/servers/1/state"} {
			p := wholePanel()
			p.servers[0].State = tt.state
			doc := open(t, p, path)
			if got := postsTo(pressed(t, doc, "Space s")); (got == "/servers/1/start") != tt.start || (got == "") == tt.start {
				t.Errorf("%s, %s: Space s posts to %q; want a start: %t", path, tt.state, got, tt.start)
			}
			stop := pressed(t, doc, "Space x")
			if stop == nil || attr(stop, "type") != "button" || (attr(stop, "popovertarget") == "stop") != tt.stop {
				t.Errorf("%s, %s: Space x presses %v; want it to ask: %t", path, tt.state, stop, tt.stop)
			}
		}
	}
	for _, key := range []string{"Space s", "Space x"} {
		if pressed(t, open(t, wholePanel(), "/servers/list"), key) != nil {
			t.Errorf("%s is for a server in the list, which one isn't said", key)
		}
	}
}

// TestKeysPressed checks the box that navigation.js shows the pressed keys in: every page of
// a logged-in user has an empty one, which screen readers don't hear, and no page before that.
func TestKeysPressed(t *testing.T) {
	for _, path := range everyPage {
		box := byTestID(open(t, wholePanel(), path), "pressed")
		if len(box) != 1 || attr(box[0], "aria-hidden") != "true" || spoken(box[0]) != "" {
			t.Errorf("%s: %d boxes, or one that isn't empty and hidden from screen readers", path, len(box))
		}
	}
	rec, _ := request(panelHandler(wholePanel()), http.MethodGet, "/login", "", nil, nil)
	if doc := parse(t, rec.Body); rec.Code != http.StatusOK || len(byTestID(doc, "pressed")) != 0 {
		t.Errorf("the login page: status %d, or it has the box", rec.Code)
	}
}
