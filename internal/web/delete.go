package web

import (
	"net/http"
	"strings"
)

// fieldConfirm is the server's name, typed to delete it.
const fieldConfirm = "confirm"

// deleteServer deletes the server in the path, once its name is typed, and
// goes to the server list. A refusal or a failure is said on the server's
// page: the server is still there, and can be deleted again.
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
		p.renderServer(w, r, status, srv, pageNotes{deletion: strings.Join(problems, " ")})
	}
}
