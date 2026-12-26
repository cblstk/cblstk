package web

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// maxAccountForm caps an account form's body: two or three passwords of at
// most cblauth.MaxPasswordLength characters, a key and a code.
const maxAccountForm = 8 << 10

// account serves the logged-in user's account page: password change,
// two-factor login on and off, and recovery codes. Every change needs the current password,
// so a stolen session cannot take the account over.
type account struct {
	accounts Accounts
	log      *slog.Logger
}

func (a *account) register(private *http.ServeMux) {
	private.HandleFunc("GET /account", a.page)
	private.HandleFunc("POST /account/password", a.changePassword)
	private.HandleFunc("POST /account/totp/on", a.totpOn)
	private.HandleFunc("POST /account/totp/off", a.totpOff)
	private.HandleFunc("POST /account/recovery", a.newRecoveryCodes)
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
	page.Notice = "Password changed. Your other sessions have ended."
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

// form reads an account form's body, answering 400 itself when it cannot.
func (a *account) form(w http.ResponseWriter, r *http.Request) (panel.Session, url.Values, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAccountForm)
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
		status, page.Error = accountError(err)
		if status == http.StatusInternalServerError {
			internalError(w, r, a.log, err)
			return
		}
	}
	// New codes are all there still, and can't be shown again: don't let a
	// failed count take their place.
	page.RecoveryLeft = len(page.RecoveryCodes)
	if page.TOTP && page.RecoveryLeft == 0 {
		s, _ := sessionFrom(r.Context())
		left, err := a.accounts.RecoveryCodesLeft(r.Context(), s)
		if err != nil {
			internalError(w, r, a.log, err)
			return
		}
		page.RecoveryLeft = left
	}
	render(w, r, a.log, status, templates.Account(page))
}

// accountError is the status and message for a failed account change;
// 500 and no message for one the user cannot act on.
func accountError(err error) (int, string) {
	switch {
	case errors.Is(err, panel.ErrTooManyAttempts):
		return http.StatusTooManyRequests, "Too many attempts: try again in a few minutes."
	case errors.Is(err, panel.ErrWrongPassword):
		return http.StatusBadRequest, "Wrong password."
	case errors.Is(err, panel.ErrWrongCode):
		return http.StatusBadRequest, "Wrong or already used code."
	case errors.Is(err, cblauth.ErrPasswordRules):
		return http.StatusBadRequest, "Use a password of 12 to 256 characters."
	case errors.Is(err, cblauth.ErrInvalidTOTPSecret):
		return http.StatusBadRequest, "The set-up key is not valid: scan the new one."
	case errors.Is(err, panel.ErrTOTPOn):
		return http.StatusConflict, "Two-factor login is already on."
	case errors.Is(err, panel.ErrTOTPOff):
		return http.StatusConflict, "Two-factor login is already off."
	}
	return http.StatusInternalServerError, ""
}

// accountPage is u's account page with two-factor login on or off. With it
// off, the page offers set-up with key, or with a new key if key is not one.
func accountPage(u panel.User, totp bool, key string) templates.AccountPage {
	page := templates.AccountPage{TOTP: totp}
	if totp {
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
