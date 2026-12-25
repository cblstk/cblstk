package web

import (
	"fmt"
	"net/http"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// contentUpdates is the page of all that updating everything would change.
func (p *pages) contentUpdates(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askContent(w, r)
	if !ok {
		return
	}
	list, err := p.panel.Updates(r.Context(), actor(r), a.srv.ID)
	if refused(w, r, err) {
		return
	}
	page, status := a.updatesPage(list), http.StatusOK
	if err != nil {
		page.Empty = ""
		status, page.Error = p.contentError(a.srv, "look up what is newer", err)
	}
	render(w, r, p.log, status, templates.Updates(page))
}

func (a contentAsk) updatesPage(list []panel.Change) templates.UpdatesPage {
	page := templates.UpdatesPage{
		Server: templates.Link{Label: a.srv.Name, URL: serverURL(a.srv.ID)}, Back: templates.Link{Label: kindLabels[a.kind], URL: contentURL(a.srv.ID, "", a.kind, nil)},
		Kind: string(a.kind), URL: contentBase(a.srv.ID) + "/updates", Running: a.srv.State.Active(), Empty: "Everything from Modrinth is up to date.",
	}
	if a.srv.Pack != "" {
		page.PackURL, page.Empty = modpackURL(a.srv.ID), "Everything else from Modrinth is up to date."
	}
	for _, c := range list {
		row := templates.UpdateRow{
			Kind: kindLabels[c.Kind], Project: projectLink(c.Project), Icon: a.imageURL(c.Project.Icon), File: c.File,
			From: versionLabel(c.From), To: versionLabel(c.To),
		}
		if c.From.ID == "" {
			row.From = "new: needed by the others"
		}
		page.Rows = append(page.Rows, row)
	}
	page.Button = fmt.Sprintf("Update everything (%d)", len(list))
	return page
}

func (p *pages) updateEverything(w http.ResponseWriter, r *http.Request) {
	if a, ok := p.askContent(w, r); ok {
		err := p.panel.UpdateEverything(r.Context(), actor(r), a.srv.ID)
		p.finishContent(w, r, a, "Updating everything. The server uses it from its next start.", "update everything", err)
	}
}
