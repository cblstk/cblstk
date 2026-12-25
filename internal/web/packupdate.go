package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const fieldBackup = "backup"

func modpackURL(id int64) string { return serverURL(id) + "/modpack" }

// packAsk is a request about the modpack of a server, from its owner.
type packAsk struct {
	contentAsk             // about the server's first kind of content
	version    modrinth.ID // the one that was picked, "" for none
	backup     bool        // back up before the update
}

// askPack reads a request about the modpack of the server in the path. It
// answers itself, with ok false, whoever may not ask, and a server that is
// made of none.
func (p *pages) askPack(w http.ResponseWriter, r *http.Request) (a packAsk, ok bool) {
	if a.srv, ok = p.owned(w, r); !ok {
		return a, false
	}
	if a.srv.Pack == "" {
		http.NotFound(w, r)
		return a, false
	}
	a.kind, a.form, a.backup = firstKind(a.srv.Software.Loader), r.URL.Query(), true
	if r.Method == http.MethodPost {
		if !readForm(w, r) {
			return a, false
		}
		a.form, a.backup = r.PostForm, r.PostForm.Get(fieldBackup) == "yes"
	}
	if name := a.form.Get(fieldVersion); name != "" || r.Method == http.MethodPost {
		var err error
		if a.version, err = modrinth.ParseID(name); err != nil {
			http.NotFound(w, r)
			return a, false
		}
	}
	return a, true
}

func (p *pages) serverModpack(w http.ResponseWriter, r *http.Request) {
	if a, ok := p.askPack(w, r); ok {
		p.renderModpack(w, r, http.StatusOK, a, "")
	}
}

func (p *pages) updateModpack(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askPack(w, r)
	if !ok {
		return
	}
	err := p.panel.UpdatePack(r.Context(), actor(r), a.srv.ID, a.version, a.backup)
	if refused(w, r, err) {
		return
	}
	if err != nil {
		status, message := p.contentError(a.srv, "update the modpack", err)
		p.renderModpack(w, r, status, a, message)
		return
	}
	http.Redirect(w, r, modpackURL(a.srv.ID), http.StatusSeeOther)
}

// modpackStatus answers the poll of the modpack page while an update goes
// on. Once the node is done, the answer fires contentEvent.
func (p *pages) modpackStatus(w http.ResponseWriter, r *http.Request) {
	a, ok := p.askPack(w, r)
	if !ok {
		return
	}
	v := p.packTask(r, a)
	if v.Task == "" {
		w.Header().Set("HX-Trigger", contentEvent)
	}
	p.render(w, r, templates.ContentTask(v))
}

// packTask reads what the node is doing with the files of a's server.
func (p *pages) packTask(r *http.Request, a packAsk) templates.ContentTaskView {
	return p.taskOf(r, a.srv, nodeapi.TaskPack, modpackURL(a.srv.ID)+"/task")
}

// renderModpack writes the page of the modpack of a's server with status,
// and with refusal, why the last update was not begun.
func (p *pages) renderModpack(w http.ResponseWriter, r *http.Request, status int, a packAsk, refusal string) {
	page := templates.ModpackPage{
		Server: templates.Link{Label: a.srv.Name, URL: serverURL(a.srv.ID)}, Kinds: contentTabs(a.srv, modrinth.Modpack),
		URL: modpackURL(a.srv.ID), Software: softwareLabel(a.srv.Software), Running: a.srv.State.Active(), Error: refusal, Task: p.packTask(r, a),
	}
	have, err := p.panel.ModpackOf(r.Context(), actor(r), a.srv.ID)
	if refused(w, r, err) {
		return
	}
	switch {
	case errors.Is(err, nodeapi.ErrBusy):
		if page.Task.Task == "" { // the panel has yet to see that the node is done
			page.Task.Task = "Finishing the update..."
		}
	case err != nil:
		var message string
		status, message = p.contentError(a.srv, "look up the modpack", err)
		page.Error = strings.TrimSpace(refusal + " " + message)
	default:
		page.Pack = &templates.ServerPackView{
			Project: projectLink(have.Project), Icon: a.imageURL(have.Project.Icon), Version: versionLabel(have.Version), Latest: len(have.Newer) == 0,
		}
		if len(have.Newer) > 0 {
			offered, ok := p.packUpdate(w, r, a, have, page.Pack)
			if !ok {
				return
			}
			status = max(status, offered)
		}
	}
	if r.Header.Get("HX-Request") == "true" {
		status = http.StatusOK // or htmx would drop it
	}
	render(w, r, p.log, status, templates.Modpack(page))
}

// packUpdate adds to v what a server that has the modpack have can be updated
// to, and what that takes for the version that a picked. It returns the
// status of the page, and ok false if it answered itself.
func (p *pages) packUpdate(w http.ResponseWriter, r *http.Request, a packAsk, have panel.ServerModpack, v *templates.ServerPackView) (status int, ok bool) {
	to, _ := modrinth.Newest(have.Newer)
	if have.Unfinished {
		v.Update = &templates.PackUpdateView{Version: string(to.ID), Button: "Finish the update to " + versionLabel(to), Unfinished: true}
		return http.StatusOK, true
	}
	if i := slices.IndexFunc(have.Newer, func(n modrinth.Version) bool { return n.ID == a.version }); i >= 0 {
		to = have.Newer[i]
	}
	pack := contentAsk{kind: modrinth.Modpack}
	for _, n := range have.Newer {
		v.Newer = append(v.Newer, templates.Option{Value: string(n.ID), Label: pack.versionLabel(n), Selected: n.ID == to.ID})
	}
	o, err := p.panel.OfferPackUpdate(r.Context(), actor(r), a.srv.ID, to.ID)
	if refused(w, r, err) {
		return 0, false
	}
	if err != nil {
		status, v.Refused = p.contentError(a.srv, "update to "+versionLabel(to), err)
		return status, true
	}
	v.Update = a.packUpdateView(o)
	return http.StatusOK, true
}

func (a packAsk) packUpdateView(o panel.PackUpdateOffer) *templates.PackUpdateView {
	v := &templates.PackUpdateView{
		Version: string(o.Version.ID), Button: "Update to " + versionLabel(o.Version), Backup: a.backup,
		Game: o.Software.Game, Misfits: o.Misfits,
	}
	if o.Version.Channel != modrinth.Release {
		v.Early = "Its author calls this version " + aChannel(o.Version.Channel) + ". It may have serious bugs."
	}
	if o.Software != a.srv.Software {
		v.Software = softwareLabel(o.Software)
	}
	for _, m := range o.Mods {
		row := templates.UpdateRow{Kind: "updated", Project: projectLink(m.Project), Icon: a.imageURL(m.Project.Icon), From: versionLabel(m.From), To: versionLabel(m.To)}
		switch {
		case m.From.ID == "":
			row.Kind, row.From = "added", ""
		case m.To.ID == "":
			row.Kind, row.To = "removed", ""
		}
		v.Mods = append(v.Mods, row)
	}
	return v
}
