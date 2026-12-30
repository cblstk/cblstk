package web

import (
	"net/http"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// serverTab is one of the tabs of a server's page.
type serverTab struct {
	label string
	icon  templates.Icon
	key   string
	page  string   // its address, below the server's
	parts []string // the first words of the addresses that belong to it
	from  panel.Role
}

// serverTabList has every tab, in order. The label of the one for content is what
// the server mainly takes.
var serverTabList = []serverTab{
	{label: "Overview", icon: templates.IconOverview, key: overviewKey, page: "", parts: []string{""}, from: panel.RoleViewer},
	{label: "Console", icon: templates.IconConsole, key: consoleKey, page: "/console", parts: []string{"console"}, from: panel.RoleViewer},
	{label: "Files", icon: templates.IconFiles, key: "g f", page: "/files", parts: []string{"files"}, from: panel.RoleOwner},
	{label: "", icon: templates.IconMods, key: "g m", page: "/content", parts: []string{"content", "modpack"}, from: panel.RoleOwner},
	{label: "Backups", icon: templates.IconBackups, key: "g b", page: "/backups", parts: []string{"backups"}, from: panel.RoleOperator},
	{label: "Settings", icon: templates.IconSettings, key: "g s", page: "/properties", parts: []string{"properties", "settings", "edit", "install", "access", "delete"}, from: panel.RoleOwner},
}

// serverTabs are the tabs of srv that by may open. If the page at path is srv's, it is
// on one of them, and keys lead to all. A tab that is left out is only not offered: its
// page refuses by itself.
func serverTabs(by panel.Actor, srv panel.Server, path string) []templates.Place {
	base := serverURL(srv.ID)
	var list []templates.Place
	for _, t := range serverTabList {
		if t.label == "" {
			t.label = kindLabels[firstKind(srv.Software.Loader)]
		}
		if t.label == "" || !panel.Can(by, srv.Role, t.from) {
			continue
		}
		p := place(base+t.page, t.label, t.icon)
		if within(path, base) {
			p.Key, p.Current = t.key, slices.Contains(t.parts, partOf(path, base))
		}
		list = append(list, p)
	}
	return list
}

// onTab reports whether the page is on the tab that key opens.
func onTab(tabs []templates.Place, key string) bool {
	return slices.ContainsFunc(tabs, func(t templates.Place) bool { return t.Current && t.Key == key })
}

// partOf is the first word of path below base, "" for base itself.
func partOf(path, base string) string {
	part, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(path, base), "/"), "/")
	return part
}

// shownAt is r as if it had asked for path: for a form that is on another page than
// the one it posts to, so that the page's own tab is the current one.
func shownAt(r *http.Request, path string) *http.Request {
	r = r.WithContext(r.Context())
	u := *r.URL
	u.Path = path
	r.URL = &u
	return r
}

// settingsParts are the parts of srv's settings that by may open.
func settingsParts(by panel.Actor, srv panel.Server, current string) []templates.Tab {
	parts := []templates.Link{{Label: "Game", URL: "/properties"}, {Label: "Server", URL: "/settings"}, {Label: "Access", URL: "/access"}}
	if by.Admin {
		parts = append(parts, templates.Link{Label: "Delete", URL: "/delete"})
	}
	var list []templates.Tab
	for _, l := range parts {
		list = append(list, templates.Tab{Link: templates.Link{Label: l.Label, URL: serverURL(srv.ID) + l.URL}, Current: l.Label == current})
	}
	return list
}

// head is what is above every page of srv, for the user of r.
func (p *pages) head(r *http.Request, srv panel.Server) templates.ServerHead {
	return templates.ServerHead{
		Link:  templates.Link{Label: srv.Name, URL: serverURL(srv.ID)},
		Tabs:  serverTabs(actor(r), srv, r.URL.Path),
		State: p.state(r, srv, ""),
	}
}

// state is srv's state block for the user of r, with players and memory while it
// has a process. Why those can't be read is said in the stats, which log it.
func (p *pages) state(r *http.Request, srv panel.Server, errMessage string) templates.StateView {
	v := stateView(actor(r), srv, errMessage)
	if !srv.State.Active() {
		return v
	}
	if st, err := p.panel.Stats(r.Context(), actor(r), srv.ID); err == nil && st.Running {
		v.Players = formatPlayers(st.Node.Players)
		v.Memory = formatBytes(st.Node.RSSBytes)
	}
	return v
}
