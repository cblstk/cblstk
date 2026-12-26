package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	providersURL = "/admin/providers"
	// providerLoginURL and a provider's id is where a login with it begins.
	providerLoginURL = "/login/provider/"
)

// The login provider form's fields.
const (
	fieldAddress      = "address"
	fieldProviderName = "name"
	fieldClientID     = "client_id"
	fieldClientSecret = "client_secret"
	fieldAccounts     = "accounts"
)

// callbackURL is the address at origin that provider id sends browsers back to.
func callbackURL(origin string, id int64) string {
	return origin + providerLoginURL + strconv.FormatInt(id, 10) + "/callback"
}

// providers serves the page where admins set up login providers. As with admin,
// the panel decides who may.
type providers struct {
	accounts Accounts
	log      *slog.Logger
	site     Site
}

func (p *providers) register(private *http.ServeMux) {
	private.HandleFunc("GET "+providersURL, p.page)
	private.HandleFunc("POST "+providersURL, p.add)
	private.HandleFunc("POST "+providersURL+"/{id}", p.change)
	private.HandleFunc("POST "+providersURL+"/{id}/remove", p.remove)
}

func (p *providers) page(w http.ResponseWriter, r *http.Request) {
	p.render(w, r, "", templates.ProviderForm{}, nil)
}

func (p *providers) add(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	typed, st := providerForm(0, r.PostForm)
	id, err := p.accounts.AddLoginProvider(r.Context(), actor(r), typed.Address, st)
	origin, _ := p.site.origin(r)
	p.render(w, r, "Added "+typed.Name+". At the provider, its callback address must be "+callbackURL(origin, id), typed, err)
}

func (p *providers) change(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	typed, st := providerForm(id, r.PostForm)
	p.render(w, r, "Saved "+typed.Name+".", typed, p.accounts.SetLoginProvider(r.Context(), actor(r), id, st))
}

func (p *providers) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s, _ := sessionFrom(r.Context())
	err := p.accounts.RemoveLoginProvider(r.Context(), s, id)
	p.render(w, r, "Removed the provider, and ended the sessions of everyone who had linked an account there.", templates.ProviderForm{}, err)
}

// providerForm is what form holds for provider id, 0 for a new one: as the page
// shows it again, which is without the secret, and as the panel takes it.
func providerForm(id int64, form url.Values) (templates.ProviderForm, panel.ProviderSettings) {
	st := panel.ProviderSettings{
		Name: form.Get(fieldProviderName), ClientID: form.Get(fieldClientID),
		ClientSecret: form.Get(fieldClientSecret), MakesAccounts: form.Get(fieldAccounts) == "on",
	}
	return templates.ProviderForm{
		ID: id, Address: form.Get(fieldAddress), Name: st.Name, ClientID: st.ClientID, MakesAccounts: st.MakesAccounts,
	}, st
}

// render writes the page with notice, or, if err is not nil, with the status
// and problems err calls for in its place and with typed still in its form. A
// refusal gets a bare 403, and a cause the admin cannot act on goes to the log
// as a 500.
func (p *providers) render(w http.ResponseWriter, r *http.Request, notice string, typed templates.ProviderForm, err error) {
	w.Header().Set("Cache-Control", "no-store")
	page, status := templates.ProvidersPage{Notice: notice}, http.StatusOK
	if err != nil {
		if status, page.Problems = providerProblems(err); status == 0 {
			fail(w, r, p.log, err)
			return
		}
		page.Notice = ""
		if errors.Is(err, oidc.ErrUnavailable) {
			p.log.Warn("login provider not added", "err", err)
		}
		if typed.ID == 0 {
			page.New = typed
		}
	}
	list, listErr := p.accounts.LoginProviders(r.Context(), actor(r))
	next, nextErr := p.accounts.NextLoginProvider(r.Context(), actor(r))
	if err := errors.Join(listErr, nextErr); err != nil {
		fail(w, r, p.log, err)
		return
	}
	origin, _ := p.site.origin(r)
	page.NewCallback = callbackURL(origin, next)
	for _, l := range list {
		row := templates.ProviderRow{
			Name: l.Name, Address: l.Issuer, Callback: callbackURL(origin, l.ID), Links: linkCount(l.Links),
			URL:  providersURL + "/" + strconv.FormatInt(l.ID, 10),
			Form: templates.ProviderForm{ID: l.ID, Name: l.Name, ClientID: l.ClientID, MakesAccounts: l.MakesAccounts},
		}
		if err != nil && typed.ID == l.ID {
			row.Form = typed
		}
		page.Providers = append(page.Providers, row)
	}
	render(w, r, p.log, status, templates.Providers(page))
}

func linkCount(n int) string {
	switch n {
	case 0:
		return "Nobody has linked an account there."
	case 1:
		return "1 user has linked an account there."
	}
	return fmt.Sprintf("%d users have linked an account there.", n)
}

// providerProblems is the status and the problems for a refused change to the
// login providers; status 0 if err is not one that the admin can act on.
func providerProblems(err error) (int, []string) {
	if pe, ok := errors.AsType[*panel.ProblemsError](err); ok {
		return http.StatusBadRequest, pe.Problems
	}
	switch {
	case errors.Is(err, oidc.ErrAddress):
		return http.StatusBadRequest, []string{"The address must be https:// and the provider's host name, such as https://codeberg.org."}
	case errors.Is(err, oidc.ErrUnavailable):
		return http.StatusBadGateway, []string{"No login provider answers at that address. The machine that runs cblstk must reach it; its log has the cause."}
	case errors.Is(err, panel.ErrProviderTaken):
		return http.StatusConflict, []string{"There is a provider with that name or address already."}
	case errors.Is(err, panel.ErrProviderNotFound):
		return http.StatusNotFound, []string{"That provider is gone already."}
	}
	return 0, nil
}
