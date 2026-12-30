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

func TestNavigation_Servers(t *testing.T) {
	for _, tt := range []struct {
		servers    int
		wantFilter bool
	}{{0, false}, {1, false}, {8, false}, {9, true}} {
		t.Run(fmt.Sprint(tt.servers), func(t *testing.T) {
			p := serversInStates(tt.servers)
			nav := navigation(t, p, goodToken, "/account")
			rows := byTestID(nav, "nav-server")
			if len(rows) != tt.servers {
				t.Fatalf("%d servers, want %d", len(rows), tt.servers)
			}
			for i, row := range rows {
				link := find(row, func(n *html.Node) bool { return n.Data == "a" })[0]
				if words := spoken(link); attr(link, "href") != serverURL(p.servers[i].ID) || !strings.Contains(words, p.servers[i].Name) || !strings.Contains(words, string(p.servers[i].State)) {
					t.Errorf("server %d is %q, to %s; want its name and state", i, words, attr(link, "href"))
				}
			}
			if got := len(byTestID(nav, "server-filter")) == 1; got != tt.wantFilter {
				t.Errorf("a filter = %t, want %t", got, tt.wantFilter)
			}
		})
	}
}

// TestNavigation_Links checks what each kind of user is offered. Hiding is only a
// courtesy: the panel refuses the pages themselves.
func TestNavigation_Links(t *testing.T) {
	everyone := []string{"/", "/servers/1", "/servers/2", "/account"}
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
// that a page below another one, such as a server's files, marks that one.
func TestNavigation_Current(t *testing.T) {
	for path, want := range map[string]string{
		"/": "/", "/servers/new": "/servers/new", "/servers/new/modpacks": "/servers/new", "/admin/users": "/admin/users",
		"/admin/offsite": "/admin/offsite", "/admin/offsite/older": "/admin/offsite/older", "/account": "/account",
		"/servers/1": "/servers/1",
	} {
		t.Run(path, func(t *testing.T) {
			p := wholePanel()
			p.servers = append(p.servers, panel.Server{ID: 11, Name: "eleven", State: nodeapi.StateStopped})
			nav := navigation(t, p, goodToken, path)
			var got []string
			for _, a := range find(nav, func(n *html.Node) bool { return attr(n, "aria-current") == "page" }) {
				got = append(got, attr(a, "href"))
			}
			if !slices.Equal(got, []string{want}) {
				t.Errorf("current are %q, want %s alone", got, want)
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
}

// TestServerStates checks the poll of the navigation: one element for each server
// that the user may see, which takes the place of the one in the page.
func TestServerStates(t *testing.T) {
	p := demoPanel()
	ids := map[string]string{}
	for _, state := range byTestID(navigation(t, p, bobToken, "/account"), "nav-state") {
		ids[attr(state, "id")] = spoken(state)
	}
	p.servers[1].State = nodeapi.StateStarting
	p.actors = nil
	rec, _ := serveAs(bobToken, p, http.MethodGet, "/servers/states", true)
	if rec.Code != http.StatusOK || !p.askedBy(panel.Session{User: bob}.Actor()) {
		t.Fatalf("status %d, asked as %v; want 200, as bob", rec.Code, p.actors)
	}
	got := map[string]string{}
	for _, state := range byTestID(parse(t, rec.Body), "nav-state") {
		if attr(state, "hx-swap-oob") != "true" {
			t.Errorf("%s takes no other's place", attr(state, "id"))
		}
		got[attr(state, "id")] = spoken(state)
	}
	if len(ids) != 2 || len(got) != 2 {
		t.Fatalf("the page has %v, the poll %v; want both servers in each", ids, got)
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

// TestMenu checks that the navigation opens over the page on a phone without
// JavaScript: as a popover, from a button outside of it.
func TestMenu(t *testing.T) {
	doc := open(t, demoPanel(), "/")
	nav := find(doc, func(n *html.Node) bool { return attr(n, "id") == "navigation" })[0]
	if attr(nav, "popover") != "auto" || nav.Data != "nav" {
		t.Errorf("the navigation is a <%s popover=%q>, want a nav that closes with Escape", nav.Data, attr(nav, "popover"))
	}
	for id, want := range map[string]string{"menu": "", "menu-close": "hide"} {
		b := byTestID(doc, id)
		if len(b) != 1 || attr(b[0], "popovertarget") != "navigation" || attr(b[0], "popovertargetaction") != want {
			t.Errorf("%s: %d buttons, or it doesn't open or close the navigation", id, len(b))
		}
	}
}
