package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// frame writes whole pages, with the navigation beside them. What is no whole page
// (blocks, images, downloads) goes without it, and so without the lookup it takes.
type frame struct {
	servers interface {
		Servers(ctx context.Context, by panel.Actor) ([]panel.Server, error)
	}
	log *slog.Logger
}

// page writes c, a whole page, with status, for the user of r.
func (f frame) page(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	r = r.WithContext(templates.WithNavigation(r.Context(), f.navigation(r)))
	render(w, r, f.log, status, c)
}

// navigation is where the user of r can go from the page at r's address. The page is
// worth showing without the servers too, so a failure to list them is only said.
func (f frame) navigation(r *http.Request) templates.Navigation {
	s, _ := sessionFrom(r.Context()) // without one it is a user who may see nothing
	v := templates.Navigation{
		Username: s.User.Username,
		Home:     templates.Tab{Link: templates.Link{Label: "Servers", URL: "/"}},
		Account:  place("/account", "Security", templates.IconTwoFactor),
	}
	list, err := f.servers.Servers(r.Context(), s.Actor())
	if err != nil {
		f.log.Warn("list the servers for the navigation", "err", err)
		v.Problem = "The servers can't be listed right now."
		list = nil
	}
	var open *panel.Server
	var tabs []templates.Place // of that one
	for i, srv := range list {
		row := templates.NavServer{
			Link: templates.Link{Label: srv.Name, URL: serverURL(srv.ID)}, State: navState(srv),
			Tabs: serverTabs(s.Actor(), srv, r.URL.Path),
		}
		if within(r.URL.Path, row.URL) {
			row.Open, open, tabs = true, &list[i], row.Tabs
		}
		v.Servers = append(v.Servers, row)
	}
	v.Line = statusLine(list, open)
	v.StatesURL = statesURL(open)
	v.HomeUp = onTab(tabs, overviewKey)
	if open != nil && canOperate(s.Actor(), *open) {
		v.Actions = actionsOf(*open)
	}
	v.Keys = keyGroups(tabs, len(list) > 0, v.Actions != nil)
	if s.Actor().Admin {
		v.New = new(place(newServerURL, "New server", templates.IconAdd))
		v.Admin = []templates.Place{
			place("/admin/users", "Users", templates.IconUsers),
			place(providersURL, "Login providers", templates.IconProviders),
			place(alertsURL, "Alerts", templates.IconAlerts),
			place(offsiteURL, "Storage", templates.IconOffsite),
			place(olderURL, "Orphaned copies", templates.IconOlder),
		}
	}
	markCurrent(r.URL.Path, navTabs(&v))
	v.AdminOpen = slices.ContainsFunc(v.Admin, func(p templates.Place) bool { return p.Current })
	return v
}

// actionsOf is what the keys do with srv.
func actionsOf(srv panel.Server) *templates.Actions {
	base := serverURL(srv.ID)
	return &templates.Actions{Server: srv.Name, StopURL: base + "/stop", BackUpURL: base + "/backups" + belowHead}
}

func place(url, label string, icon templates.Icon) templates.Place {
	return templates.Place{Tab: templates.Tab{Link: templates.Link{Label: label, URL: url}}, Icon: icon}
}

// navTabs are the links of v that can be current, but for the servers: of an
// open one that is a tab.
func navTabs(v *templates.Navigation) []*templates.Tab {
	tabs := []*templates.Tab{&v.Home, &v.Account.Tab}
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

func navState(srv panel.Server) templates.NavState {
	return templates.NavState{ID: strconv.FormatInt(srv.ID, 10), Label: string(srv.State), Class: stateClass(srv.State)}
}

// statusLine is what the line at the bottom says about list, the servers that the
// user may see. open is the one that the page is about, nil if it is about none.
func statusLine(list []panel.Server, open *panel.Server) templates.StatusLine {
	line := templates.StatusLine{Server: "Servers"}
	if open != nil {
		line.Server, line.State = open.Name, new(navState(*open))
	}
	if len(list) > 0 {
		running := 0
		for _, srv := range list {
			if srv.State == nodeapi.StateRunning {
				running++
			}
		}
		line.Running = fmt.Sprintf("%d of %d running", running, len(list))
	}
	return line
}

// statesURL is what the navigation asks for the states as they are now. It names
// the server that the page is about, as the status line shows that one.
func statesURL(open *panel.Server) string {
	if open == nil {
		return "/servers/states"
	}
	return "/servers/states?server=" + strconv.FormatInt(open.ID, 10)
}

// serverStates answers the poll of the navigation with the state of each server
// that the user may see, and with what the status line says.
func (p *pages) serverStates(w http.ResponseWriter, r *http.Request) {
	list, err := p.panel.Servers(r.Context(), actor(r))
	if err != nil {
		fail(w, r, p.log, err)
		return
	}
	var open *panel.Server
	states := make([]templates.NavState, 0, len(list))
	for i, srv := range list {
		states = append(states, navState(srv))
		if strconv.FormatInt(srv.ID, 10) == r.URL.Query().Get("server") {
			open = &list[i]
		}
	}
	p.render(w, r, templates.NavStates(states, statusLine(list, open)))
}
