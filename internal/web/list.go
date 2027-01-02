package web

import (
	"fmt"
	"net/http"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// manyServers is how many servers the start page shows as cards.
const manyServers = 8

const (
	listURL = "/servers/list"
	onList  = "?on=list" // on the address of an action: answer with the list, not with the head of a server's page
)

// serverList is the start page.
func (p *pages) serverList(w http.ResponseWriter, r *http.Request) {
	list, ok := p.listOf(w, r)
	if !ok {
		return
	}
	page := templates.ServerListPage{
		List: p.listView(r, list), CanCreate: actor(r).Admin,
		Running: runningText(actor(r)), Source: templates.Link{Label: "Source code", URL: version.Homepage},
	}
	if n, ok := p.panel.NewRelease(actor(r)); ok {
		page.NewRelease = newReleaseView(n)
	}
	if on, ok := p.panel.ChecksReleases(actor(r)); ok {
		page.ReleaseCheck = releaseCheckView(on)
	}
	p.frame.page(w, r, http.StatusOK, templates.ServerList(page))
}

// runningText names the cblstk that runs. Its version is for admins, who update it.
func runningText(by panel.Actor) string {
	if !by.Admin {
		return "cblstk"
	}
	return "cblstk " + version.Get().Version
}

// serverListBlock answers the poll of the list.
func (p *pages) serverListBlock(w http.ResponseWriter, r *http.Request) {
	if list, ok := p.listOf(w, r); ok {
		p.render(w, r, templates.Servers(p.listView(r, list)))
	}
}

// listOf loads the servers that the user of r may see, answering itself when it
// cannot.
func (p *pages) listOf(w http.ResponseWriter, r *http.Request) ([]panel.Server, bool) {
	list, err := p.panel.Servers(r.Context(), actor(r))
	if err != nil {
		fail(w, r, p.log, err)
		return nil, false
	}
	return list, true
}

func (p *pages) listView(r *http.Request, list []panel.Server) templates.ServersView {
	v := templates.ServersView{URL: listURL, Rows: len(list) > manyServers, Empty: "You have no servers yet. Ask an admin for a role on one."}
	if actor(r).Admin {
		v.Empty = "No servers yet."
	}
	for _, srv := range list {
		item := listItem(srv, p.state(r, srv, ""))
		v.Control = v.Control || item.State.Control
		v.Servers = append(v.Servers, item)
	}
	return v
}

// listItem is srv in the list, with state from the head of its own page.
func listItem(srv panel.Server, state templates.StateView) templates.ServerItem {
	state.Name, state.Target = fmt.Sprintf("server-%d", srv.ID), "#server-list"
	state.Keys = false // it is one of many
	state.StartURL += onList
	state.StopURL += onList
	item := templates.ServerItem{
		Link: templates.Link{Label: srv.Name, URL: serverURL(srv.ID)}, State: state,
		Players: "none", Memory: fmt.Sprintf("up to %d MB", srv.MemLimitMB), Port: srv.Port,
	}
	if srv.State.Active() {
		item.Players = "unknown"
	}
	if state.Players != "" {
		item.Players = state.Players
	}
	if state.Memory != "" {
		item.Memory = fmt.Sprintf("%s of %d MB", state.Memory, srv.MemLimitMB)
	}
	return item
}

// fromList reports whether the action that r asks for is on the list.
func fromList(r *http.Request) bool { return r.URL.Query().Get("on") == "list" }

// listAfter answers an action on server id with the list, and with why it failed.
func (p *pages) listAfter(w http.ResponseWriter, r *http.Request, id int64, message string) {
	list, ok := p.listOf(w, r)
	if !ok {
		return
	}
	for _, srv := range list {
		if srv.ID == id && message != "" {
			message = srv.Name + ": " + message
		}
	}
	p.render(w, r, templates.ServersAfter(p.listView(r, list), message))
}
