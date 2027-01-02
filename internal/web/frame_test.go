package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

// serversInStates is a panel with n servers, one after the other in each state.
func serversInStates(n int) *fakePanel {
	p := &fakePanel{}
	for i := range n {
		states := nodeapi.States()
		p.servers = append(p.servers, panel.Server{ID: int64(i + 1), Name: fmt.Sprintf("server-%d", i+1), Port: 25565 + i, State: states[i%len(states)]})
	}
	return p
}

// navigation is the navigation of the page at path, as the user of token sees it.
func navigation(t *testing.T, p Panel, token, path string) *html.Node {
	t.Helper()
	rec, _ := serveAs(token, p, http.MethodGet, path, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, rec.Code)
	}
	found := find(parse(t, rec.Body), func(n *html.Node) bool { return attr(n, "id") == "navigation" })
	if len(found) != 1 {
		t.Fatalf("GET %s: %d navigations, want 1", path, len(found))
	}
	return found[0]
}

// goesTo are the addresses that the links in n lead to.
func goesTo(n *html.Node) []string {
	var list []string
	for _, a := range find(n, func(n *html.Node) bool { return n.Data == "a" }) {
		list = append(list, attr(a, "href"))
	}
	return list
}

// byTestID are the elements in n that have id as their data-testid.
func byTestID(n *html.Node, id string) []*html.Node {
	return find(n, func(n *html.Node) bool { return attr(n, "data-testid") == id })
}

// isUnfolded reports whether details, a folder in the tree, shows what is in it.
func isUnfolded(details *html.Node) bool {
	return slices.ContainsFunc(details.Attr, func(a html.Attribute) bool { return a.Key == "open" })
}

// TestNames checks that what leads to a page has the name that is the page's title.
func TestNames(t *testing.T) {
	for path, want := range map[string]string{
		"/servers/new": "New server", "/admin/users": "Users", "/admin/providers": "Login providers", "/admin/alerts": "Alerts",
		"/admin/offsite": "Storage", "/admin/offsite/older": "Orphaned copies", "/account": "Security",
	} {
		doc := open(t, wholePanel(), path)
		links := find(navigation(t, wholePanel(), goodToken, path), func(n *html.Node) bool { return attr(n, "href") == path })
		titles := find(doc, func(n *html.Node) bool { return n.Data == "h1" })
		if len(links) != 1 || len(titles) != 1 || spoken(links[0]) != want || spoken(titles[0]) != want {
			t.Errorf("%s: %d links and %d titles, want one of each called %q", path, len(links), len(titles), want)
		}
	}
}

// folders are the names of the folders in the tree nav, and which of them are
// unfolded.
func folders(nav *html.Node) (all, unfolded []string) {
	for _, d := range find(nav, func(n *html.Node) bool { return n.Data == "details" }) {
		name := strings.Fields(spoken(find(d, func(n *html.Node) bool { return n.Data == "summary" })[0]))
		all = append(all, strings.Join(name, " "))
		if isUnfolded(d) {
			unfolded = append(unfolded, all[len(all)-1])
		}
	}
	return all, unfolded
}

// TestNavigation_Folders checks that every server, admin and account are folders, and
// that only the one with the page that is open is unfolded.
func TestNavigation_Folders(t *testing.T) {
	servers := []string{"Pages of demo", "Pages of smp"}
	for _, tt := range []struct {
		path, token  string
		want         []string
		wantUnfolded []string
	}{
		{"/", goodToken, append(slices.Clone(servers), "Admin", "Preferences alice"), nil},
		{"/servers/new", goodToken, append(slices.Clone(servers), "Admin", "Preferences alice"), nil},
		{"/servers/2", goodToken, append(slices.Clone(servers), "Admin", "Preferences alice"), []string{"Pages of smp"}},
		{"/servers/1/console", bobToken, append(slices.Clone(servers), "Preferences bob"), []string{"Pages of demo"}},
		{"/admin/users", goodToken, append(slices.Clone(servers), "Admin", "Preferences alice"), []string{"Admin"}},
		{"/account", bobToken, append(slices.Clone(servers), "Preferences bob"), []string{"Preferences bob"}},
	} {
		t.Run(tt.path, func(t *testing.T) {
			p := demoPanel()
			p.servers[0].Role, p.servers[1].Role = panel.RoleViewer, panel.RoleViewer
			all, unfolded := folders(navigation(t, p, tt.token, tt.path))
			if !slices.Equal(all, tt.want) || !slices.Equal(unfolded, tt.wantUnfolded) {
				t.Errorf("folders %q, unfolded %q; want %q, and %q", all, unfolded, tt.want, tt.wantUnfolded)
			}
		})
	}
}

// TestNavigation_TabsOfEach checks that each server's folder has what its user may
// open there, by the role on that server.
func TestNavigation_TabsOfEach(t *testing.T) {
	p := demoPanel()
	p.servers[0].Role, p.servers[1].Role = panel.RoleOwner, panel.RoleOperator
	var got []string
	for _, tabs := range byTestID(navigation(t, p, bobToken, "/account"), "nav-tabs") {
		got = append(got, strings.Join(goesTo(tabs), " "))
	}
	want := []string{"/servers/1 /servers/1/console /servers/1/files /servers/1/backups /servers/1/properties", "/servers/2 /servers/2/console /servers/2/backups"}
	if !slices.Equal(got, want) {
		t.Errorf("the folders lead to %q, want %q", got, want)
	}
}

func TestNavigation_Servers(t *testing.T) {
	for _, n := range []int{0, 1, 9, 30} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			p := serversInStates(n)
			nav := navigation(t, p, goodToken, "/account")
			rows := byTestID(nav, "nav-server")
			if len(rows) != n {
				t.Fatalf("%d servers, want %d", len(rows), n)
			}
			for i, row := range rows {
				link := find(row, func(n *html.Node) bool { return n.Data == "a" })[0]
				if words := spoken(link); attr(link, "href") != serverURL(p.servers[i].ID) || !strings.Contains(words, p.servers[i].Name) || !strings.Contains(words, string(p.servers[i].State)) {
					t.Errorf("server %d is %q, to %s; want its name and state", i, words, attr(link, "href"))
				}
			}
		})
	}
}

// TestNavigation_Links checks what each kind of user is offered. Hiding is only a
// courtesy: the panel refuses the pages themselves.
func TestNavigation_Links(t *testing.T) {
	everyone := []string{"/servers/1", "/servers/2", "/account"}
	admins := []string{"/servers/new", "/admin/users", "/admin/providers", "/admin/alerts", "/admin/offsite", "/admin/offsite/older"}
	for _, tt := range []struct {
		name, token string
		wantAdmin   bool
	}{{"admin", goodToken, true}, {"user", bobToken, false}} {
		t.Run(tt.name, func(t *testing.T) {
			links := goesTo(navigation(t, demoPanel(), tt.token, "/"))
			for _, to := range everyone {
				if !slices.Contains(links, to) {
					t.Errorf("no link to %s, only %q", to, links)
				}
			}
			for _, to := range admins {
				if slices.Contains(links, to) != tt.wantAdmin {
					t.Errorf("a link to %s = %t, want %t", to, !tt.wantAdmin, tt.wantAdmin)
				}
			}
		})
	}
}

// TestNavigation_Current checks that the page that is open is the only one marked, and
// that a page below another one, such as a server's files, marks that one. The start
// page is marked in the status line.
func TestNavigation_Current(t *testing.T) {
	for path, want := range map[string]string{
		"/": "", "/servers/new": "/servers/new", "/servers/new/modpacks": "/servers/new", "/admin/users": "/admin/users",
		"/admin/offsite": "/admin/offsite", "/admin/offsite/older": "/admin/offsite/older", "/account": "/account",
		"/servers/1": "/servers/1", "/servers/1/files": "/servers/1/files", "/servers/11": "/servers/11",
	} {
		t.Run(path, func(t *testing.T) {
			p := wholePanel()
			p.servers = append(p.servers, panel.Server{ID: 11, Name: "eleven", State: nodeapi.StateStopped})
			nav := navigation(t, p, goodToken, path)
			var got []string
			for _, a := range find(nav, func(n *html.Node) bool { return attr(n, "aria-current") == "page" }) {
				got = append(got, attr(a, "href"))
			}
			if strings.Join(got, " ") != want {
				t.Errorf("current are %q, want %q alone", got, want)
			}
		})
	}
}

// TestNavigation_NoList checks that a page still shows when the servers can't be
// listed, and that the navigation says so without the cause.
func TestNavigation_NoList(t *testing.T) {
	p := &fakePanel{listErr: errors.New("disk on fire")}
	rec, logs := serve(p, http.MethodGet, "/account", false)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `data-testid="nav-problem"`) || strings.Contains(body, "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("status %d, logs %q; want the page, that there is no list, and the cause only in the log", rec.Code, logs)
	}
}

// TestNavigation_OnlyOnPages checks that what is no whole page doesn't list the
// servers, and that nobody sees the navigation before the login.
func TestNavigation_OnlyOnPages(t *testing.T) {
	for _, path := range []string{"/servers/1/state", "/servers/1/stats", "/servers/1/install", "/static/logo.svg"} {
		p := demoPanel()
		rec, _ := serve(p, http.MethodGet, path, true)
		if rec.Code != http.StatusOK || p.lists != 0 || strings.Contains(rec.Body.String(), `id="navigation"`) {
			t.Errorf("GET %s: status %d, listed the servers %d times; want 200 and never", path, rec.Code, p.lists)
		}
	}
	p := demoPanel()
	rec, _ := serveAs("", p, http.MethodGet, "/login", false)
	if rec.Code != http.StatusOK || p.lists != 0 || strings.Contains(rec.Body.String(), `id="navigation"`) {
		t.Errorf("login: status %d, listed the servers %d times; want 200, never and no navigation", rec.Code, p.lists)
	}
	wantBody(t, rec.Body.String(), `class="stack"`, `cbl<span class="ember">stk</span>`)
}

// TestServerStates checks the poll of the navigation: an element for each server that
// the user may see, in the tree and in the list, which takes the place of the one
// in the page.
func TestServerStates(t *testing.T) {
	p := demoPanel()
	ids := map[string]string{}
	inBoth := func(doc *html.Node) []*html.Node {
		return append(byTestID(doc, "nav-state"), byTestID(doc, "picker-state")...)
	}
	for _, state := range inBoth(open(t, p, "/account")) {
		ids[attr(state, "id")] = spoken(state)
	}
	p.servers[1].State = nodeapi.StateStarting
	p.actors = nil
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/states", true)
	if rec.Code != http.StatusOK || !p.askedBy(panel.Session{User: bob}.Actor()) {
		t.Fatalf("status %d, asked as %v; want 200, as bob", rec.Code, p.actors)
	}
	got := map[string]string{}
	for _, state := range inBoth(parse(t, rec.Body)) {
		if attr(state, "hx-swap-oob") != "true" {
			t.Errorf("%s takes no other's place", attr(state, "id"))
		}
		got[attr(state, "id")] = spoken(state)
	}
	if len(ids) != 4 || len(got) != 4 {
		t.Fatalf("the page has %v, the poll %v; want both servers, in the tree and in the list", ids, got)
	}
	for id, was := range ids {
		want := map[string]string{"running": "running", "crashed": "starting"}[was]
		if got[id] != want {
			t.Errorf("%s was %s and is %q, want %s", id, was, got[id], want)
		}
	}

	p.listErr = errors.New("disk on fire")
	if rec, logs := serve(p, http.MethodGet, "/servers/states", true); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("without a list: status %d, body %q; want 500 and the cause only in the log", rec.Code, rec.Body)
	}
}

// TestStatesOfTheLine checks what the poll says about the status line: how many
// servers run, and the state of the server that the page is about, if the user
// may see it.
func TestStatesOfTheLine(t *testing.T) {
	for _, tt := range []struct {
		name, page string
		wantState  string
	}{
		{name: "no server's page", page: "/account"},
		{name: "a server's page", page: "/servers/2/console", wantState: "starting"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := demoPanel()
			list := find(navigation(t, p, bobToken, tt.page), func(n *html.Node) bool { return attr(n, "hx-get") != "" })
			if len(list) != 1 {
				t.Fatalf("%d polls in the navigation, want 1", len(list))
			}
			p.servers[1].State = nodeapi.StateStarting
			rec, _ := serveAs(bobToken, p, http.MethodGet, attr(list[0], "hx-get"), true)
			doc := parse(t, rec.Body)
			states, running := byTestID(doc, "line-state"), byTestID(doc, "line-running")
			if len(running) != 1 || spoken(running[0]) != "1 of 2 running" || attr(running[0], "hx-swap-oob") != "true" {
				t.Errorf("%d counts for the line, want that 1 of 2 runs", len(running))
			}
			if rec.Code != http.StatusOK || (len(states) == 1) != (tt.wantState != "") {
				t.Fatalf("status %d, %d states for the line", rec.Code, len(states))
			}
			if len(states) == 1 && (spoken(states[0]) != tt.wantState || attr(states[0], "title") != tt.wantState || attr(states[0], "hx-swap-oob") != "true") {
				t.Errorf("the line gets the state %q, want %s in the place of the one there", spoken(states[0]), tt.wantState)
			}
		})
	}
	for _, other := range []string{"9", "x", ""} { // no such server, or none of the user's
		rec, _ := serveAs(bobToken, demoPanel(), http.MethodGet, "/servers/states?server="+other, true)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "line-state") {
			t.Errorf("server %q: status %d, body %q; want 200 and no state for the line", other, rec.Code, rec.Body)
		}
	}
}

// TestLine checks the status line of each kind of page: where it leads, the server
// that the page is about with its state, how many run, and who is logged in.
func TestLine(t *testing.T) {
	broken := demoPanel()
	broken.listErr = errors.New("disk on fire")
	for _, tt := range []struct {
		name, path  string
		panel       Panel
		wantServer  string // its words
		wantRunning string // "" is no count
		wantCurrent []string
	}{
		{"start page", "/", demoPanel(), "Servers", "1 of 2 running", []string{"/"}},
		{"account", "/account", demoPanel(), "Servers", "1 of 2 running", []string{"/account"}},
		{"new server", "/servers/new", demoPanel(), "Servers", "1 of 2 running", nil},
		{"a server's tab", "/servers/1/console", demoPanel(), "demo running", "1 of 2 running", nil},
		{"no servers", "/account", serversInStates(0), "Servers", "", []string{"/account"}},
		{"no list", "/account", broken, "Servers", "", []string{"/account"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := serveAs(goodToken, tt.panel, http.MethodGet, tt.path, false)
			lines := byTestID(parse(t, rec.Body), "line")
			if rec.Code != http.StatusOK || len(lines) != 1 {
				t.Fatalf("status %d, %d lines; want 200 and one", rec.Code, len(lines))
			}
			server := byTestID(lines[0], "line-server")
			if len(server) != 1 {
				t.Fatalf("%d servers in the line, want 1", len(server))
			}
			if words := strings.Join(strings.Fields(spoken(server[0])), " "); words != tt.wantServer || attr(server[0], "popovertarget") != "picker" {
				t.Errorf("the server is %q, and opens %q; want %q, and the list", words, attr(server[0], "popovertarget"), tt.wantServer)
			}
			var running string
			for _, n := range byTestID(lines[0], "line-running") {
				running = spoken(n)
			}
			if running != tt.wantRunning {
				t.Errorf("says %q, want %q", running, tt.wantRunning)
			}
			if links := goesTo(lines[0]); !slices.Equal(links, []string{"/", "/account"}) {
				t.Errorf("leads to %q", links)
			}
			home := find(lines[0], func(n *html.Node) bool { return n.Data == "a" && attr(n, "href") == "/" })[0]
			marks := find(home, func(n *html.Node) bool { return n.Data == "svg" })
			if len(marks) != 1 || attr(marks[0], "aria-hidden") != "true" || spoken(home) != "cblstk" {
				t.Errorf("the link to the start page has %d marks and says %q; want one hidden from screen readers, and cblstk", len(marks), spoken(home))
			}
			var current []string
			for _, a := range find(lines[0], func(n *html.Node) bool { return attr(n, "aria-current") == "page" }) {
				current = append(current, attr(a, "href"))
			}
			if !slices.Equal(current, tt.wantCurrent) {
				t.Errorf("current are %q, want %q", current, tt.wantCurrent)
			}
			if who := byTestID(lines[0], "line-user"); len(who) != 1 || spoken(who[0]) != "alice" {
				t.Errorf("%d users in the line, want alice", len(who))
			}
		})
	}
}

// TestPicker checks the server list that opens from the status line: each server that
// the user may see, with its state in words, and the row that Enter opens.
func TestPicker(t *testing.T) {
	broken := &fakePanel{listErr: errors.New("disk on fire")}
	for _, tt := range []struct {
		name, path string
		panel      *fakePanel
		wantPicked string // the server that the list starts at
		wantWords  string // instead of servers
	}{
		{name: "a server's page", path: "/servers/3/backups", panel: serversInStates(6), wantPicked: "/servers/3"},
		{name: "no server's page", path: "/account", panel: serversInStates(30)},
		{name: "no servers", path: "/account", panel: serversInStates(0), wantWords: "No servers yet."},
		{name: "no list", path: "/account", panel: broken, wantWords: "The servers can't be listed right now."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc := open(t, tt.panel, tt.path)
			list := find(doc, func(n *html.Node) bool { return attr(n, "id") == "picker" })
			if len(list) != 1 || attr(list[0], "popover") != "auto" {
				t.Fatalf("%d lists, want one that closes with Escape", len(list))
			}
			rows := byTestID(list[0], "picker-server")
			if len(rows) != len(tt.panel.servers) {
				t.Fatalf("%d rows, want %d", len(rows), len(tt.panel.servers))
			}
			var picked string
			for i, row := range rows {
				srv, link := tt.panel.servers[i], find(row, func(n *html.Node) bool { return n.Data == "a" })[0]
				if words := strings.Fields(spoken(link)); !slices.Equal(words, []string{srv.Name, string(srv.State)}) || attr(link, "href") != serverURL(srv.ID) {
					t.Errorf("row %d is %q, to %s; want its name and state", i, words, attr(link, "href"))
				}
				if slices.Contains(strings.Fields(attr(link, "class")), "picked") {
					picked += attr(link, "href")
				}
			}
			if picked != tt.wantPicked {
				t.Errorf("starts at %q, want %q", picked, tt.wantPicked)
			}
			if filter := len(byTestID(list[0], "server-filter")); (filter == 1) != (len(rows) > 0) {
				t.Errorf("%d filters for %d servers", filter, len(rows))
			}
			if !strings.Contains(spoken(list[0]), tt.wantWords) || strings.Contains(spoken(list[0]), "fire") {
				t.Errorf("says %q, want %q", spoken(list[0]), tt.wantWords)
			}
		})
	}
}

// TestMenu checks that the tree opens over the page on a phone without JavaScript:
// as a popover, from a button in the line that closes it too.
func TestMenu(t *testing.T) {
	doc := open(t, demoPanel(), "/")
	nav := find(doc, func(n *html.Node) bool { return attr(n, "id") == "navigation" })[0]
	if attr(nav, "popover") != "auto" || nav.Data != "nav" {
		t.Errorf("the navigation is a <%s popover=%q>, want a nav that closes with Escape", nav.Data, attr(nav, "popover"))
	}
	menu := byTestID(byTestID(doc, "line")[0], "menu")
	if len(menu) != 1 || attr(menu[0], "popovertarget") != "navigation" || attr(menu[0], "popovertargetaction") != "" {
		t.Errorf("%d buttons in the line, or it doesn't open and close the navigation", len(menu))
	}
	if len(byTestID(nav, "menu")) != 0 {
		t.Error("the button is in what it opens")
	}
}

// TestUnreachable checks that each page with the navigation has the notice that cblstk can't
// be reached, hidden until panel.js shows it, and that the request which finds that out
// doesn't wait for ever. The pages without the navigation ask for nothing by themselves.
func TestUnreachable(t *testing.T) {
	for _, path := range []string{"/", "/servers/1", "/account"} {
		doc := open(t, wholePanel(), path)
		notice := byTestID(doc, "unreachable")
		if len(notice) != 1 || !hasAttr(notice[0], "hidden") || attr(notice[0], "role") != "alert" || !strings.Contains(spoken(notice[0]), "can't be reached") {
			t.Errorf("%s: %d notices, want one that is hidden and is read out once it shows", path, len(notice))
		}
		asks := find(doc, func(n *html.Node) bool { return strings.HasPrefix(attr(n, "hx-get"), "/servers/states") })
		if len(asks) != 1 || attr(asks[0], "hx-request") != `{"timeout":10000}` {
			t.Errorf("%s: the request for the states has no end", path)
		}
	}
	rec, _ := serveAs("", wholePanel(), http.MethodGet, "/login", false)
	if len(byTestID(parse(t, rec.Body), "unreachable")) != 0 {
		t.Error("the login page has the notice, and nothing that would show it")
	}
}
