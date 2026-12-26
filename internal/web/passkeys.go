package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// maxPasskeyForm caps the body of a form that can hold a device's answer: a few
// kilobytes, for the largest keys and signatures. The other account forms, with
// a few passwords and codes, are smaller.
const maxPasskeyForm = 32 << 10

// passkeyOrigin is where the browser that sent r, which guard has let through,
// can use passkeys: the public URL, or localhost without one. It reports false
// for one that reaches the panel in any other way.
func (s Site) passkeyOrigin(r *http.Request) (cblauth.PasskeyOrigin, bool) {
	origin, ok := s.origin(r)
	if !ok {
		return cblauth.PasskeyOrigin{}, false
	}
	return cblauth.ParsePasskeyOrigin(origin)
}

// beginPasskeyLogin answers passkey.js with the options for
// navigator.credentials.get, or with the text to show.
func (a *auth) beginPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	origin, ok := a.site.passkeyOrigin(r)
	if !ok {
		http.Error(w, "Passkeys don't work at this address.", http.StatusNotFound)
		return
	}
	options, err := a.accounts.BeginPasskeyLogin(origin, clientIP(r, a.site))
	switch {
	case errors.Is(err, panel.ErrTooManyAttempts):
		http.Error(w, "Too many attempts: try again in a few minutes.", http.StatusTooManyRequests)
	case err != nil:
		internalError(w, r, a.log, err)
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(options)) // an error means that the browser is gone
	}
}

// passkeyLogin logs in with the device's answer, which passkey.js posts as a
// form so that the browser follows the redirect or shows the page.
func (a *auth) passkeyLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPasskeyForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	page := templates.LoginPage{Next: localPath(r.PostForm.Get("next"))}
	token, _, err := a.accounts.PasskeyLogin(r.Context(), []byte(r.PostForm.Get("answer")))
	switch {
	case errors.Is(err, panel.ErrPasskeyExpired):
		page.Error = "That took too long: try again."
		a.renderLogin(w, r, http.StatusUnauthorized, page)
	case errors.Is(err, panel.ErrBadLogin):
		a.log.Info("passkey login refused", "err", err)
		page.Error = "That passkey can't log you in: log in with your password. It may have been removed."
		a.renderLogin(w, r, http.StatusUnauthorized, page)
	case err != nil:
		internalError(w, r, a.log, err)
	default:
		a.startSession(w, r, token, page.Next)
	}
}

// beginPasskey checks the password and a code, then shows the button with
// which the browser makes the passkey: browsers want a click just before.
func (a *account) beginPasskey(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	origin, ok := a.site.passkeyOrigin(r)
	if !ok {
		http.Error(w, "passkeys don't work at this address", http.StatusNotFound)
		return
	}
	code, _ := secondFactor(form)
	options, err := a.accounts.BeginPasskey(r.Context(), s, origin, form.Get("password"), code, form.Get("name"))
	page := accountPage(s.User, s.User.TOTP, "")
	page.NewPasskey = options
	a.render(w, r, http.StatusOK, page, err)
}

// addPasskey stores the passkey that the browser has made.
func (a *account) addPasskey(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	err := a.accounts.AddPasskey(r.Context(), s, []byte(form.Get("answer")))
	if errors.Is(err, cblauth.ErrBadPasskey) {
		a.log.Info("new passkey refused", "err", err)
	}
	page := accountPage(s.User, s.User.TOTP, "")
	page.Notice = "Passkey added. You can log in with it from now on."
	a.render(w, r, http.StatusOK, page, err)
}

func (a *account) removePasskey(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	code, _ := secondFactor(form)
	err := a.accounts.RemovePasskey(r.Context(), s, formID(form, "passkey"), form.Get("password"), code)
	page := accountPage(s.User, s.User.TOTP, "")
	page.Notice = "Passkey removed. Your other sessions have ended."
	a.render(w, r, http.StatusOK, page, err)
}

// formID is the id in form's field, or 0, which nothing has, if it is no number.
func formID(form url.Values, field string) int64 {
	id, err := strconv.ParseInt(form.Get(field), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// passkeyRows is list as the Account page shows it.
func passkeyRows(list []panel.Passkey) []templates.PasskeyRow {
	var rows []templates.PasskeyRow
	for _, k := range list {
		row := templates.PasskeyRow{ID: k.ID, Name: k.Name, Added: k.Added.UTC().Format(dayLabel), LastUsed: "never"}
		if !k.LastUsed.IsZero() {
			row.LastUsed = k.LastUsed.UTC().Format(dayLabel)
		}
		rows = append(rows, row)
	}
	return rows
}
