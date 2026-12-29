package web

import (
	"net/http"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// fieldConfirm is the server's name, typed to delete it.
const fieldConfirm = "confirm"

// serverDelete is the page that deletes the server in the path.
func (p *pages) serverDelete(w http.ResponseWriter, r *http.Request) {
	srv, ok := p.server(w, r)
	if !ok {
		return
	}
	if !actor(r).Admin { // the page alone asks the panel nothing
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.renderDelete(w, r, http.StatusOK, srv, "")
}

// renderDelete writes that page with status, and why the server was not deleted.
func (p *pages) renderDelete(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, problem string) {
	p.frame.page(w, r, status, templates.Delete(templates.DeletePage{
		Server: p.head(r, srv), Parts: settingsParts(actor(r), srv, "Delete"),
		Delete: templates.DeleteView{URL: serverURL(srv.ID) + "/delete", Name: srv.Name, Error: problem},
	}))
}

// deleteServer deletes the server in the path, once its name is typed, and
// goes to the server list. A refusal or a failure is said on the page it came
// from: the server is still there, and can be deleted again.
func (p *pages) deleteServer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	err := p.panel.Delete(r.Context(), actor(r), id, r.PostForm.Get(fieldConfirm))
	if err == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if refused(w, r, err) {
		return
	}
	p.log.Warn("delete a server", "server_id", id, "err", err)
	status, problems := serverError(err)
	if status == 0 {
		status, problems = http.StatusInternalServerError, []string{"Not everything could be deleted. The log says why; delete the server again to finish."}
	}
	if srv, ok := p.server(w, r); ok {
		p.renderDelete(w, r, status, srv, strings.Join(problems, " "))
	}
}
