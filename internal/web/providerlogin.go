package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	// providerLoginURL and a provider's id is where a login with it begins.
	providerLoginURL = "/login/provider/"
	// providerCookie holds what only the browser that was sent to a provider
	// may bring back, and where it goes after the login.
	providerCookie = "cblstk_provider"
	// maxProviderCookie is less than the 4096 bytes that browsers keep.
	maxProviderCookie = 3000
)

// callbackURL is the address at origin that provider id sends browsers back to.
func callbackURL(origin string, id int64) string {
	return origin + providerLoginURL + strconv.FormatInt(id, 10) + "/callback"
}

// providerLogin serves both steps of a login with a provider. The second also
// ends what a user began on the Account page: a provider knows one address to
// send browsers back to.
type providerLogin struct {
	auth    *auth
	account *account
}

func (p *providerLogin) register(public *http.ServeMux) {
	public.HandleFunc("GET "+providerLoginURL+"{id}", p.begin)
	public.HandleFunc("GET "+providerLoginURL+"{id}/callback", p.callback)
}

// begin sends the browser to the provider in the path. It is a link and not a
// form, since the Content-Security-Policy lets no form lead to another site.
func (p *providerLogin) begin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathID(r)
	origin, here := p.auth.site.origin(r)
	if !ok || !here {
		http.NotFound(w, r)
		return
	}
	next := localPath(r.URL.Query().Get("next"))
	if crossOrigin(r) { // or any site could use up this address's tries
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	switch _, err := p.auth.session(r.Context(), r); {
	case err == nil:
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	case !errors.Is(err, panel.ErrNoSession):
		internalError(w, r, p.auth.log, err)
		return
	}
	to, err := p.auth.accounts.BeginProviderLogin(r.Context(), id, callbackURL(origin, id), clientIP(r, p.auth.site))
	if err != nil {
		p.failed(w, r, next, err)
		return
	}
	p.auth.site.setProviderCookie(w, to, next)
	http.Redirect(w, r, to.URL, http.StatusSeeOther)
}

// callback finishes a login or a link with what the browser brings back. A
// browser that is logged in gets its Account page, any other the login page.
func (p *providerLogin) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s, err := p.auth.session(r.Context(), r)
	loggedIn := err == nil
	if err != nil && !errors.Is(err, panel.ErrNoSession) {
		internalError(w, r, p.auth.log, err)
		return
	}
	browser, next := readProviderCookie(r)
	from := panel.FromProvider{Provider: id, State: r.URL.Query().Get("state"), Code: r.URL.Query().Get("code"), Browser: browser}
	answer, err := p.auth.accounts.AnswerFromProvider(r.Context(), from, s)
	switch {
	case loggedIn && (err != nil || answer.Linking):
		p.account.linked(w, withSession(r, s), answer.Provider, err)
	case err != nil:
		p.failed(w, r, next, err)
	default:
		p.auth.startSession(w, r, answer.Token, next)
	}
}

// failed writes the login page with why a login with a provider failed. The
// cause, which can tell of the panel's network, goes to the log.
func (p *providerLogin) failed(w http.ResponseWriter, r *http.Request, next string, err error) {
	status, message := explain(providerErrors, err)
	if status == http.StatusInternalServerError {
		internalError(w, r, p.auth.log, err)
		return
	}
	p.auth.log.Info("login with a provider failed", "err", err)
	p.auth.renderLogin(w, r, status, templates.LoginPage{Next: next, Error: message})
}

// setProviderCookie keeps in the browser what it must bring back from a
// provider, and next, a local path. Of two logins begun at once only the later
// can be finished. The callback comes from another site, by a plain link, which
// SameSite=Lax allows.
func (s Site) setProviderCookie(w http.ResponseWriter, to panel.ToProvider, next string) {
	value := url.Values{"state": {to.Browser}, "next": {next}}.Encode()
	if len(value) > maxProviderCookie {
		value = url.Values{"state": {to.Browser}}.Encode()
	}
	s.setCookie(w, &http.Cookie{Name: providerCookie, Value: value, Path: providerLoginURL, MaxAge: int(panel.ProviderTimeout.Seconds())})
}

// readProviderCookie is what setProviderCookie stored, "" and "/" if nothing.
func readProviderCookie(r *http.Request) (browser, next string) {
	var values url.Values
	if c, err := r.Cookie(providerCookie); err == nil {
		values, _ = url.ParseQuery(c.Value) // what is broken is not there
	}
	return values.Get("state"), localPath(values.Get("next"))
}

// providerErrors are the failures of a login or link with a provider that the
// user can act on.
var providerErrors = []failure{
	{panel.ErrTooManyAttempts, http.StatusTooManyRequests, "Too many attempts: try again in a few minutes."},
	{oidc.ErrUnavailable, http.StatusBadGateway, "The login provider can't be reached right now: try again later."},
	{oidc.ErrRefused, http.StatusBadRequest, "The login provider did not confirm who you are: start again."},
	{panel.ErrProviderExpired, http.StatusBadRequest, "That took too long, or began in another browser: start again."},
	{panel.ErrProviderNotFound, http.StatusNotFound, "That login provider is no longer there."},
	{panel.ErrBadLogin, http.StatusUnauthorized, "The login provider did not confirm who you are, or your account here is disabled."},
	{panel.ErrNotLinked, http.StatusForbidden, "Nobody here has linked that account. Log in with your password and link it on the Account page, or ask an admin."},
	{panel.ErrUsernameTaken, http.StatusConflict, "The username you have there is taken here. If it is yours, log in with your password and link the account on the Account page. If not, ask an admin."},
	{panel.ErrInvalidUsername, http.StatusConflict, "The username you have there can't be one here. Ask an admin for an account, then link the two on the Account page."},
	{panel.ErrLinked, http.StatusConflict, "You have linked an account there already: remove that link first."},
	{panel.ErrLinkTaken, http.StatusConflict, "Another user has linked that account."},
	{panel.ErrLinkNotFound, http.StatusNotFound, "That link is already gone."},
}

// providerButtons are the login page's links that log in with a provider and go
// on to next.
func providerButtons(list []panel.ProviderButton, next string) []templates.ProviderButton {
	var buttons []templates.ProviderButton
	for _, b := range list {
		buttons = append(buttons, templates.ProviderButton{
			Name: b.Name, URL: providerLoginURL + strconv.FormatInt(b.ID, 10) + "?next=" + url.QueryEscape(next),
		})
	}
	return buttons
}

// beginLink checks the password and a code, then shows a link to the provider:
// the Content-Security-Policy would block a redirect there after a form.
func (a *account) beginLink(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	origin, ok := a.site.origin(r)
	if !ok {
		http.Error(w, "login providers don't work at this address", http.StatusNotFound)
		return
	}
	id := formID(form, "provider")
	code, _ := secondFactor(form)
	to, err := a.accounts.BeginLink(r.Context(), s, id, form.Get("password"), code, callbackURL(origin, id))
	page := accountPage(s.User, s.User.TOTP, "")
	if err == nil {
		a.site.setProviderCookie(w, to, "/account")
		page.Continue = templates.ProviderButton{Name: to.Provider, URL: to.URL}
	}
	a.render(w, r, http.StatusOK, page, err)
}

// linked writes the page after a browser has come back from provider to link an
// account there, or, if err is not nil, with why that failed.
func (a *account) linked(w http.ResponseWriter, r *http.Request, provider string, err error) {
	if err != nil {
		a.log.Info("link to a provider failed", "err", err)
	}
	s, _ := sessionFrom(r.Context())
	page := accountPage(s.User, s.User.TOTP, "")
	page.Notice = "Linked. You can log in with " + provider + " from now on."
	a.render(w, r, http.StatusOK, page, err)
}

func (a *account) unlink(w http.ResponseWriter, r *http.Request) {
	s, form, ok := a.form(w, r)
	if !ok {
		return
	}
	code, _ := secondFactor(form)
	err := a.accounts.Unlink(r.Context(), s, formID(form, "provider"), form.Get("password"), code)
	page := accountPage(s.User, s.User.TOTP, "")
	page.Notice = "Link removed. Your other sessions have ended."
	a.render(w, r, http.StatusOK, page, err)
}

// loadProviders fills in the providers, with what the user has linked there.
func (a *account) loadProviders(r *http.Request, page *templates.AccountPage) error {
	s, _ := sessionFrom(r.Context())
	links, err := a.accounts.ProviderLinks(r.Context(), s)
	if err != nil {
		return err
	}
	var linked []string
	for _, l := range links {
		row := templates.LinkRow{ID: l.Provider, Name: l.Name, As: l.As}
		if l.Linked {
			page.Linked = append(page.Linked, row)
			linked = append(linked, l.Name)
		} else {
			page.Linkable = append(page.Linkable, row)
		}
	}
	page.LoginBy = strings.Join(linked, ", ")
	if origin, ok := a.site.origin(r); !ok {
		page.LinkOnlyAt = origin
	}
	return nil
}
