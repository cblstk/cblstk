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
		p.renderAccess(w, r, http.StatusOK, srv, templates.AccessView{})
	}
}

// renderAccess writes that page with status, and note's notice or error.
func (p *pages) renderAccess(w http.ResponseWriter, r *http.Request, status int, srv panel.Server, note templates.AccessView) {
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
// 500.
func (p *pages) changeAccess(change accessChange) http.HandlerFunc {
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
		status, view := http.StatusOK, templates.AccessView{Notice: notice}
		if err != nil {
			if status, view.Error = accessError(err); status == 0 {
				fail(w, r, p.log, err)
				return
			}
			view.Notice = ""
		}
		if srv, ok := p.server(w, r); ok {
			p.renderAccess(w, r, status, srv, view)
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

// accessView is server id's access section for by, an owner or an admin:
// grants, the roles by may grant, and which grants by may revoke. It keeps
// v's notice and error.
func accessView(by panel.Actor, id int64, grants []panel.Grant, v templates.AccessView) templates.AccessView {
	base := serverURL(id) + "/access"
	v.GrantURL, v.RevokeURL = base+"/grant", base+"/revoke"
	for _, role := range grantable {
		if panel.MayChangeRole(by, "", role) {
			v.Roles = append(v.Roles, string(role))
		}
	}
	for _, g := range grants {
		v.Grants = append(v.Grants, templates.GrantRow{
			Username: g.Username, Role: string(g.Role), CanRevoke: panel.MayChangeRole(by, g.Role, ""),
		})
	}
	return v
}
