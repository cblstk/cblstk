package web

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// frame writes whole pages, with the sidebar beside them. What is no whole page
// (blocks, images, downloads) goes without it, and so without the lookup it takes.
type frame struct {
	servers interface {
		Servers(ctx context.Context, by panel.Actor) ([]panel.Server, error)
	}
	log *slog.Logger
}

// manyServers is how many servers the sidebar shows without a filter.
const manyServers = 8

// page writes c, a whole page, with status, for the user of r.
func (f frame) page(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	r = r.WithContext(templates.WithSidebar(r.Context(), f.sidebar(r)))
	render(w, r, f.log, status, c)
}

// sidebar is where the user of r can go from the page at r's address. The page is
// worth showing without the servers too, so a failure to list them is only said.
func (f frame) sidebar(r *http.Request) templates.Sidebar {
	s, _ := sessionFrom(r.Context()) // without one it is a user who may see nothing
	v := templates.Sidebar{
		Username: s.User.Username,
		Home:     place("/", "Servers", templates.IconServer),
		Account:  place("/account", "Account", templates.IconAccount),
	}
	list, err := f.servers.Servers(r.Context(), s.Actor())
	if err != nil {
		f.log.Warn("list the servers for the sidebar", "err", err)
		v.Problem = "The servers can't be listed right now."
	}
	for _, srv := range list {
		row := templates.SidebarServer{Link: templates.Link{Label: srv.Name, URL: serverURL(srv.ID)}, State: sidebarState(srv)}
		if within(r.URL.Path, row.URL) {
			row.Tabs = serverTabs(s.Actor(), srv, r.URL.Path)
		}
		v.Servers = append(v.Servers, row)
	}
	v.Many = len(list) > manyServers
	if s.Actor().Admin {
		v.New = new(place(newServerURL, "New server", templates.IconNewServer))
		v.Admin = []templates.Place{
			place("/admin/users", "Users", templates.IconUsers),
			place(providersURL, "Login providers", templates.IconProviders),
			place(alertsURL, "Alerts", templates.IconAlerts),
			place(offsiteURL, "Off-site backups", templates.IconOffsite),
			place(olderURL, "Older copies", templates.IconOlder),
		}
	}
	markCurrent(r.URL.Path, sidebarTabs(&v))
	return v
}

func place(url, label string, icon templates.Icon) templates.Place {
	return templates.Place{Tab: templates.Tab{Link: templates.Link{Label: label, URL: url}}, Icon: icon}
}

// sidebarTabs are the links of v that can be current, but for the servers: of an
// open one that is a tab.
func sidebarTabs(v *templates.Sidebar) []*templates.Tab {
	tabs := []*templates.Tab{&v.Home.Tab, &v.Account.Tab}
	if v.New != nil {
		tabs = append(tabs, &v.New.Tab)
	}
	for i := range v.Admin {
		tabs = append(tabs, &v.Admin[i].Tab)
	}
	return tabs
}

// markCurrent marks the tab whose page is at path, or the closest one above it:
// a form that is refused is shown at the address it was sent to.
func markCurrent(path string, tabs []*templates.Tab) {
	if path == "/servers" { // where that form is sent to
		path = newServerURL
	}
	var closest *templates.Tab
	for _, t := range tabs {
		if within(path, t.URL) && (closest == nil || len(t.URL) > len(closest.URL)) {
			closest = t
		}
	}
	if closest != nil {
		closest.Current = true
	}
}

// within reports whether path is url or below it.
func within(path, url string) bool { return path == url || strings.HasPrefix(path, url+"/") }

func sidebarState(srv panel.Server) templates.SidebarState {
	return templates.SidebarState{ID: "sidebar-state-" + strconv.FormatInt(srv.ID, 10), Label: string(srv.State), Class: stateClass(srv.State)}
}

// serverStates answers the poll of the sidebar with the state of each server
// that the user may see.
func (p *pages) serverStates(w http.ResponseWriter, r *http.Request) {
	list, err := p.panel.Servers(r.Context(), actor(r))
	if err != nil {
		fail(w, r, p.log, err)
		return
	}
	states := make([]templates.SidebarState, 0, len(list))
	for _, srv := range list {
		states = append(states, sidebarState(srv))
	}
	p.render(w, r, templates.SidebarStates(states))
}
