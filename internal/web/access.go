package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// accessChange changes who has which role on server id, as the form asks,
// and says what it did. The panel decides whether by may.
type accessChange func(ctx context.Context, a Accounts, by panel.Actor, id int64, form url.Values) (string, error)

// accessNote is what the last change of the roles did, or why it was refused and what
// was typed.
type accessNote struct {
	granted, revoked templates.Note
	typed            url.Values
}

// granting and revoking are the parts of an accessNote that say what each change did.
func granting(n *accessNote) *templates.Note { return &n.granted }
func revoking(n *accessNote) *templates.Note { return &n.revoked }

func grantRole(ctx context.Context, a Accounts, by panel.Actor, id int64, form url.Values) (string, error) {
	name, role := form.Get("username"), panel.Role(form.Get("role"))
	return name + " is now " + string(role) + " here.", a.GrantRole(ctx, by, id, name, role)
}

func revokeRole(ctx context.Context, a Accounts, by panel.Actor, id int64, form url.Values) (string, error) {
	name := form.Get("username")
	return name + " no longer has a role here.", a.RevokeRole(ctx, by, id, name)
}

// serverAccess is the page of who has which role on the server in the path.
func (p *pages) serverAccess(w http.ResponseWriter, r *http.Request) {
	if srv, ok := p.owned(w, r); ok {
		p.renderAccess(w, r, http.StatusOK, srv, accessNote{})
	}
}

// renderAccess writes that page with status and what note says.
func (p *pages) renderAccess(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, note accessNote) {
	by := actor(r)
	grants, err := p.accounts.Roles(r.Context(), by, srv.ID)
	if err != nil {
		fail(w, r, p.log, err)
		return
	}
	p.frame.page(w, r, status, templates.Access(templates.AccessPage{
		Server: p.head(r, srv), Parts: settingsParts(by, srv, "Access"), Access: accessView(by, srv.ID, grants, note),
	}))
}

// changeAccess makes change on the server in the path and writes the
// page of its roles with what it did, or with why it failed if it broke one of
// the panel's rules. Anyone who may not manage the server's roles gets a
// bare 403 or 404, and a cause the user cannot act on goes to the log as a
// 500. says is the part of the page's note for it.
func (p *pages) changeAccess(change accessChange, says func(*accessNote) *templates.Note) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !readForm(w, r) {
			return
		}
		notice, err := change(r.Context(), p.accounts, actor(r), id, r.PostForm)
		status, said, typed := http.StatusOK, templates.Note{Notice: notice}, url.Values(nil)
		if err != nil {
			var problem string
			if status, problem = accessError(err); status == 0 {
				fail(w, r, p.log, err)
				return
			}
			said, typed = templates.Note{Problems: []string{problem}}, r.PostForm
		}
		note := accessNote{typed: typed}
		*says(&note) = said
		if srv, ok := p.server(w, r); ok {
			p.renderAccess(w, r, status, srv, note)
		}
	}
}

// accessError is the status and message for a role change that broke one
// of the panel's rules; status 0 if err is not such a change.
func accessError(err error) (int, string) {
	switch {
	case errors.Is(err, panel.ErrOwnerRole):
		return http.StatusForbidden, "Only an admin can grant, change or revoke the owner role."
	case errors.Is(err, panel.ErrUserNotFound):
		return http.StatusNotFound, "No user has that name."
	case errors.Is(err, panel.ErrInvalidRole):
		return http.StatusBadRequest, "Pick viewer, operator or owner."
	}
	return 0, ""
}

// grantable are the roles, weakest first, for the grant form.
var grantable = []panel.Role{panel.RoleViewer, panel.RoleOperator, panel.RoleOwner}

// accessView is server id's roles for by, an owner or an admin: grants, the roles by
// may grant, which grants by may revoke, and what note says.
func accessView(by panel.Actor, id int64, grants []panel.Grant, note accessNote) templates.AccessView {
	base := serverURL(id) + "/access"
	v := templates.AccessView{GrantURL: base + "/grant", RevokeURL: base + "/revoke", Granted: note.granted, Revoked: note.revoked}
	if len(note.granted.Problems) > 0 {
		v.Username = note.typed.Get("username")
	}
	for _, role := range grantable {
		if panel.MayChangeRole(by, "", role) {
			v.Roles = append(v.Roles, templates.Option{Value: string(role), Label: string(role), Selected: string(role) == note.typed.Get("role")})
		}
	}
	for _, g := range grants {
		v.Grants = append(v.Grants, templates.GrantRow{
			Username: g.Username, Role: string(g.Role), CanRevoke: panel.MayChangeRole(by, g.Role, ""),
		})
	}
	return v
}
