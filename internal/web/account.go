package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// account serves the logged-in user's account page: password change,
// two-factor login on and off, recovery codes, passkeys and links to login
// providers. Every change needs
// the current password, so a stolen session cannot take the account over.
type account struct {
	accounts Accounts
	log      *slog.Logger
	site     Site
	frame    frame
}

func (a *account) register(private *http.ServeMux) {
	private.HandleFunc("GET /account", a.page)
	private.HandleFunc("POST /account/password", a.changePassword)
	private.HandleFunc("POST /account/totp/on", a.totpOn)
	private.HandleFunc("POST /account/totp/off", a.totpOff)
	private.HandleFunc("POST /account/recovery", a.newRecoveryCodes)
	private.HandleFunc("POST /account/passkeys/begin", a.beginPasskey)
	private.HandleFunc("POST /account/passkeys", a.addPasskey)
	private.HandleFunc("POST /account/passkeys/remove", a.remove("passkey", Accounts.RemovePasskey, "Passkey removed. Your other sessions have ended."))
	private.HandleFunc("POST /account/providers/link", a.beginLink)
	private.HandleFunc("POST /account/providers/unlink", a.remove("provider", Accounts.Unlink, "Link removed. Your other sessions have ended."))
}

func (a *account) page(w http.ResponseWriter, r *http.Request) {
	s, _ := sessionFrom(r.Context())
	a.render(w, r, http.StatusOK, accountPage(s.User, s.User.TOTP, ""), nil)
}

func (a *account) changePassword(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	page := accountPage(s.User, s.User.TOTP, "")
	if form.Get("next") != form.Get("again") {
		page.Error = "The new passwords do not match."
		a.render(w, r, http.StatusBadRequest, page, nil)
		return
	}
	code, _ := secondFactor(form)
	err := a.accounts.ChangePassword(r.Context(), s, form.Get("current"), code, form.Get("next"))
	page.Notice = "Password changed. Your other sessions have ended. Passkeys and linked accounts still work: remove any below that you do not know."
	a.render(w, r, http.StatusOK, page, err)
}

func (a *account) totpOn(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	secret := form.Get("secret")
	codes, err := a.accounts.EnableTOTP(r.Context(), s, form.Get("password"), secret, form.Get("code"))
	if err != nil {
		// Keep the key the user has just scanned, unless it is no key.
		a.render(w, r, http.StatusOK, accountPage(s.User, s.User.TOTP, secret), err)
		return
	}
	page := accountPage(s.User, true, "")
	page.RecoveryCodes = codes
	page.Notice = "Two-factor login is on. Every login now needs a code from the app."
	a.render(w, r, http.StatusOK, page, nil)
}

func (a *account) totpOff(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	code, _ := secondFactor(form)
	err := a.accounts.DisableTOTP(r.Context(), s, form.Get("password"), code)
	page := accountPage(s.User, err != nil && s.User.TOTP, "") // on failure, as it was
	page.Notice = "Two-factor login is off."
	a.render(w, r, http.StatusOK, page, err)
}

func (a *account) newRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	code, _ := secondFactor(form)
	codes, err := a.accounts.NewRecoveryCodes(r.Context(), s, form.Get("password"), code)
	page := accountPage(s.User, err == nil || s.User.TOTP, "")
	if err == nil {
		page.RecoveryCodes = codes
	}
	page.Notice = "You have new recovery codes. The old ones no longer work."
	a.render(w, r, http.StatusOK, page, err)
}

// remove handles a form that removes one of the user's ways to log in: the one
// whose id is in field.
func (a *account) remove(field string, do func(a Accounts, ctx context.Context, s panel.Session, id int64, password, code string) error, notice string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, form, ok := a.form(w, r)
		if !ok {
			return
		}
		code, _ := secondFactor(form)
		err := do(a.accounts, r.Context(), s, formID(form, field), form.Get("password"), code)
		page := accountPage(s.User, s.User.TOTP, "")
		page.Notice = notice
		a.render(w, r, http.StatusOK, page, err)
	}
}

// form reads an account form's body, answering 400 itself when it cannot.
func (a *account) form(w http.ResponseWriter, r *http.Request) (panel.Session, url.Values, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPasskeyForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return panel.Session{}, nil, false
	}
	s, _ := sessionFrom(r.Context())
	return s, r.PostForm, true
}

// render writes page with status, or, if err is not nil, with the status
// and message err calls for in place of the notice. A cause the user
// cannot act on goes to the log as a 500. The page can hold a TOTP key or
// recovery codes, so no response is stored.
func (a *account) render(w http.ResponseWriter, r *http.Request, status int, page templates.AccountPage, err error) {
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		page.Notice = ""
		status, page.Error = explain(slices.Concat(accountErrors, providerErrors), err)
		if status == http.StatusInternalServerError {
			internalError(w, r, a.log, err)
			return
		}
	}
	if err := a.load(r, &page); err != nil {
		if len(page.RecoveryCodes) == 0 {
			internalError(w, r, a.log, err)
			return
		}
		// New codes can't be shown again: a failure must not take their place.
		a.log.Error("account page", "err", err)
	}
	a.frame.page(w, r, status, templates.Account(page))
}

// load fills in what every account page shows: the recovery codes left, the
// passkeys and the login providers.
func (a *account) load(r *http.Request, page *templates.AccountPage) error {
	if origin, ok := a.site.passkeyOrigin(r); ok {
		page.PasskeyHost = origin.Host()
	}
	s, _ := sessionFrom(r.Context())
	page.RecoveryLeft = len(page.RecoveryCodes) // new ones are all there still
	if page.TOTP && page.RecoveryLeft == 0 {
		left, err := a.accounts.RecoveryCodesLeft(r.Context(), s)
		if err != nil {
			return err
		}
		page.RecoveryLeft = left
	}
	list, err := a.accounts.Passkeys(r.Context(), s)
	if err != nil {
		return err
	}
	page.Passkeys = passkeyRows(list)
	return a.loadProviders(r, page)
}

// failure is an error that the user can act on, and how to answer it.
type failure struct {
	err     error
	status  int
	message string
}

// explain is the status and message for err, from the first of list that it is;
// 500 and no message for one the user cannot act on.
func explain(list []failure, err error) (int, string) {
	for _, f := range list {
		if errors.Is(err, f.err) {
			return f.status, f.message
		}
	}
	return http.StatusInternalServerError, ""
}

// accountErrors are the failures of an account change that the user can act
// on, next to providerErrors.
var accountErrors = []failure{
	{panel.ErrWrongPassword, http.StatusBadRequest, "Wrong password."},
	{panel.ErrNoPassword, http.StatusConflict, "Your account has no password to confirm that with: an admin can give it one."},
	{panel.ErrWrongCode, http.StatusBadRequest, "Wrong or already used code."},
	{cblauth.ErrPasswordRules, http.StatusBadRequest, "Use a password of 12 to 256 characters."},
	{cblauth.ErrInvalidTOTPSecret, http.StatusBadRequest, "The set-up key is not valid: scan the new one."},
	{panel.ErrTOTPOn, http.StatusConflict, "Two-factor login is already on."},
	{panel.ErrTOTPOff, http.StatusConflict, "Two-factor login is already off."},
	{panel.ErrPasskeyName, http.StatusBadRequest, "Give the passkey a name of 1 to 64 characters."},
	{panel.ErrPasskeyExpired, http.StatusBadRequest, "That took too long: start again."},
	{cblauth.ErrBadPasskey, http.StatusBadRequest, "The answer of your device was refused: start again."},
	{panel.ErrPasskeyKnown, http.StatusConflict, "That passkey was already added."},
	{panel.ErrPasskeyNotFound, http.StatusNotFound, "That passkey is already gone."},
	{panel.ErrNoSession, http.StatusUnauthorized, "Your session has ended: log in again."},
}

// accountPage is u's account page with two-factor login on or off. With it
// off, the page offers set-up with key, or with a new key if key is not one. An
// account without a password is offered none, since it can't confirm it.
func accountPage(u panel.User, totp bool, key string) templates.AccountPage {
	page := templates.AccountPage{TOTP: totp, NoPassword: u.NoPassword}
	if totp || u.NoPassword {
		return page
	}
	secret, err := cblauth.ParseTOTPSecret(key)
	if err != nil {
		secret = cblauth.NewTOTPSecret()
	}
	page.TOTPKey = secret.String()
	page.TOTPURI = cblauth.OTPAuthURI(secret, u.Username)
	return page
}
