package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// maxPasskeyForm caps the body of a form that can hold a device's answer: a few
// kilobytes, for the largest keys and signatures. The other account forms, with
// a few passwords and codes, are smaller.
const maxPasskeyForm = 32 << 10

// passkeyOrigin is where a browser that sent host, which guard has let
// through, can use passkeys: the public URL, or localhost without one. It
// reports false for one that reaches the panel in any other way.
func (s Site) passkeyOrigin(host string) (cblauth.PasskeyOrigin, bool) {
	if !s.behindProxy() {
		return cblauth.ParsePasskeyOrigin("http://" + strings.ToLower(host))
	}
	if !strings.EqualFold(host, s.Public.host) {
		return cblauth.PasskeyOrigin{}, false
	}
	return cblauth.ParsePasskeyOrigin(s.Public.String())
}

// beginPasskeyLogin answers passkey.js with the options for
// navigator.credentials.get, or with the text to show.
func (a *auth) beginPasskeyLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	origin, ok := a.site.passkeyOrigin(r.Host)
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
	origin, ok := a.site.passkeyOrigin(r.Host)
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
	id, _ := strconv.ParseInt(form.Get("passkey"), 10, 64) // 0, which no passkey has, if it is no number
	code, _ := secondFactor(form)
	err := a.accounts.RemovePasskey(r.Context(), s, id, form.Get("password"), code)
	page := accountPage(s.User, s.User.TOTP, "")
	page.Notice = "Passkey removed. Your other sessions have ended."
	a.render(w, r, http.StatusOK, page, err)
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
