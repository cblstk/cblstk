package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// maxForm caps the body of an admin or access form: a username and a
// checkbox or a role.
const maxForm = 4 << 10

// admin serves the user management pages. The panel decides who may use
// them: every call goes to it as the session's user, and it refuses
// anyone but an admin.
type admin struct {
	accounts Accounts
	log      *slog.Logger
}

// userAction is a change an admin can make to a user from the list.
type userAction struct {
	// do makes the change, returning a generated password if it made one.
	do func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error)
	// notice says what was done; %s is the username.
	notice string
}

// userActions are the changes POST /admin/users/{id}/{action} can make.
var userActions = map[string]userAction{
	"disable": {notice: "Disabled %s and ended their sessions.",
		do: func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error) {
			return "", a.SetDisabled(ctx, by, id, true)
		}},
	"enable": {notice: "Enabled %s.",
		do: func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error) {
			return "", a.SetDisabled(ctx, by, id, false)
		}},
	"reset-password": {notice: "New password for %s, shown only now:",
		do: func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error) {
			return a.ResetPassword(ctx, by, id)
		}},
	"reset-totp": {notice: "Turned two-factor login off for %s and ended their sessions.",
		do: func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error) {
			return "", a.ResetTOTP(ctx, by, id)
		}},
	"make-admin": {notice: "%s is now an admin.",
		do: func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error) {
			return "", a.SetAdmin(ctx, by, id, true)
		}},
	"remove-admin": {notice: "%s is no longer an admin and their sessions have ended.",
		do: func(ctx context.Context, a Accounts, by panel.Actor, id int64) (string, error) {
			return "", a.SetAdmin(ctx, by, id, false)
		}},
}

func (a *admin) register(private *http.ServeMux) {
	private.HandleFunc("GET /admin/users", a.users)
	private.HandleFunc("POST /admin/users", a.create)
	private.HandleFunc("POST /admin/users/{id}/{action}", a.change)
}

func (a *admin) users(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, templates.UsersPage{}, nil, 0)
}

func (a *admin) create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	u, password, err := a.accounts.CreateUser(r.Context(), actor(r), r.PostForm.Get("username"), r.PostForm.Get("admin") == "on")
	page := templates.UsersPage{Notice: "Added " + u.Username + ". Their password, shown only now:", Password: password}
	a.render(w, r, http.StatusOK, page, err, 0)
}

func (a *admin) change(w http.ResponseWriter, r *http.Request) {
	act, known := userActions[r.PathValue("action")]
	id, ok := pathID(r)
	if !known || !ok {
		http.NotFound(w, r)
		return
	}
	password, err := act.do(r.Context(), a.accounts, actor(r), id)
	page := templates.UsersPage{Notice: act.notice, Password: password}
	a.render(w, r, http.StatusOK, page, err, id)
}

// render writes the user list with page's notice, or, if err is not nil,
// with the status and message err calls for in its place. A notice names
// user id by filling its %s. A refusal gets a bare 403 or 404, and a cause
// the user cannot act on goes to the log as a 500. The page can hold a
// generated password, so no response is stored.
func (a *admin) render(w http.ResponseWriter, r *http.Request, status int, page templates.UsersPage, err error, id int64) {
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		if status, page.Error = adminError(err); status == 0 {
			a.fail(w, r, err)
			return
		}
		page.Notice, page.Password = "", ""
	}
	by := actor(r)
	list, err := a.accounts.Users(r.Context(), by)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	page.Users = make([]templates.UserRow, 0, len(list))
	who := "the user" // if the list no longer has them
	for _, u := range list {
		if u.ID == id {
			who = u.Username
		}
		page.Users = append(page.Users, templates.UserRow{
			Username: u.Username, Admin: u.Admin, Disabled: u.Disabled, TOTP: u.TOTP,
			Self: u.ID == by.UserID, ActionURL: "/admin/users/" + strconv.FormatInt(u.ID, 10),
		})
	}
	if id != 0 {
		page.Notice = fmt.Sprintf(page.Notice, who)
	}
	render(w, r, a.log, status, templates.Users(page))
}

// fail answers a refusal (see refused) and 500 otherwise.
func (a *admin) fail(w http.ResponseWriter, r *http.Request, err error) {
	if !refused(w, r, err) {
		internalError(w, r, a.log, err)
	}
}

// adminError is the status and message for a change that broke one of the
// panel's rules; status 0 if err is not such a change.
func adminError(err error) (int, string) {
	switch {
	case errors.Is(err, panel.ErrSelf):
		return http.StatusBadRequest, "Admins cannot disable themselves or remove their own admin role."
	case errors.Is(err, panel.ErrLastAdmin):
		return http.StatusConflict, "The panel needs at least one enabled admin."
	case errors.Is(err, panel.ErrInvalidUsername):
		return http.StatusBadRequest, "Use 1 to 32 of a-z, 0-9, _, . and -, starting with a letter or digit."
	case errors.Is(err, panel.ErrUsernameTaken):
		return http.StatusConflict, "That username is taken."
	}
	return 0, ""
}
