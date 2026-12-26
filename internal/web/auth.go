package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	// sessionCookie holds the session token; the panel keeps only its hash.
	sessionCookie = "cblstk_session"
	// maxLoginForm caps the login form's body: a username, a password of at
	// most auth.MaxPasswordLength characters, a code and a path.
	maxLoginForm = 8 << 10
)

// Accounts is what the web layer needs from the panel's accounts.
// *panel.Accounts implements it.
type Accounts interface {
	Login(ctx context.Context, username, password, code, clientIP string) (string, panel.Session, error)
	BeginPasskeyLogin(site cblauth.PasskeyOrigin, clientIP string) (string, error)
	PasskeyLogin(ctx context.Context, answer []byte) (string, panel.Session, error)
	Session(ctx context.Context, token string) (panel.Session, error)
	Logout(ctx context.Context, s panel.Session) error
	HasUsers(ctx context.Context) (bool, error)
	ChangePassword(ctx context.Context, s panel.Session, current, code, next string) error
	EnableTOTP(ctx context.Context, s panel.Session, password, secret, code string) ([]string, error)
	DisableTOTP(ctx context.Context, s panel.Session, password, code string) error
	NewRecoveryCodes(ctx context.Context, s panel.Session, password, code string) ([]string, error)
	RecoveryCodesLeft(ctx context.Context, s panel.Session) (int, error)
	ProviderButtons(ctx context.Context) ([]panel.ProviderButton, error)
	BeginProviderLogin(ctx context.Context, provider int64, callback, clientIP string) (panel.ToProvider, error)
	AnswerFromProvider(ctx context.Context, from panel.FromProvider, current panel.Session) (panel.ProviderAnswer, error)
	ProviderLinks(ctx context.Context, s panel.Session) ([]panel.ProviderLink, error)
	BeginLink(ctx context.Context, s panel.Session, provider int64, password, code, callback string) (panel.ToProvider, error)
	Unlink(ctx context.Context, s panel.Session, provider int64, password, code string) error
	Passkeys(ctx context.Context, s panel.Session) ([]panel.Passkey, error)
	BeginPasskey(ctx context.Context, s panel.Session, site cblauth.PasskeyOrigin, password, code, name string) (string, error)
	AddPasskey(ctx context.Context, s panel.Session, answer []byte) error
	RemovePasskey(ctx context.Context, s panel.Session, id int64, password, code string) error

	// User management; the panel refuses these to anyone but an admin.
	Users(ctx context.Context, by panel.Actor) ([]panel.User, error)
	CreateUser(ctx context.Context, by panel.Actor, name string, admin bool) (panel.User, string, error)
	ResetPassword(ctx context.Context, by panel.Actor, id int64) (string, error)
	ResetTOTP(ctx context.Context, by panel.Actor, id int64) error
	SetDisabled(ctx context.Context, by panel.Actor, id int64, disabled bool) error
	SetAdmin(ctx context.Context, by panel.Actor, id int64, admin bool) error

	// Login providers; the panel refuses these to anyone but an admin.
	LoginProviders(ctx context.Context, by panel.Actor) ([]panel.LoginProvider, error)
	NextLoginProvider(ctx context.Context, by panel.Actor) (int64, error)
	AddLoginProvider(ctx context.Context, by panel.Actor, address string, st panel.ProviderSettings) (int64, error)
	SetLoginProvider(ctx context.Context, by panel.Actor, id int64, st panel.ProviderSettings) error
	RemoveLoginProvider(ctx context.Context, s panel.Session, id int64) error

	// Server roles; the panel refuses these to anyone but the server's
	// owners and admins.
	Roles(ctx context.Context, by panel.Actor, serverID int64) ([]panel.Grant, error)
	GrantRole(ctx context.Context, by panel.Actor, serverID int64, username string, role panel.Role) error
	RevokeRole(ctx context.Context, by panel.Actor, serverID int64, username string) error
}

type sessionKey struct{}

// sessionFrom returns the session require put in ctx.
func sessionFrom(ctx context.Context) (panel.Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(panel.Session)
	return s, ok
}

// auth serves the login and logout routes and guards every other route.
type auth struct {
	accounts Accounts
	log      *slog.Logger
	site     Site
}

func (a *auth) register(public, private *http.ServeMux) {
	public.HandleFunc("GET /login", a.loginPage)
	public.HandleFunc("POST /login", a.login)
	public.HandleFunc("POST /login/passkey/begin", a.beginPasskeyLogin)
	public.HandleFunc("POST /login/passkey", a.passkeyLogin)
	private.HandleFunc("POST /logout", a.logout)
}

// require serves next only for a request with a live session, which it
// puts in the request's context. Without one, a page is redirected to the
// login form and comes back after it; htmx is told to go there; a
// WebSocket upgrade is refused.
func (a *auth) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, err := a.session(r.Context(), r)
		if errors.Is(err, panel.ErrNoSession) {
			toLogin(w, r)
			return
		}
		if err != nil {
			internalError(w, r, a.log, err)
			return
		}
		next.ServeHTTP(w, withSession(r, s))
	})
}

// withSession is r with s, its live session, for handlers and pages.
func withSession(r *http.Request, s panel.Session) *http.Request {
	ctx := context.WithValue(r.Context(), sessionKey{}, s)
	return r.WithContext(templates.WithViewer(ctx, templates.Viewer{Username: s.User.Username, Admin: s.User.Admin}))
}

// session looks up the session r's cookie names.
func (a *auth) session(ctx context.Context, r *http.Request) (panel.Session, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return panel.Session{}, panel.ErrNoSession
	}
	return a.accounts.Session(ctx, c.Value)
}

// toLogin answers a request that needs a session and has none.
func toLogin(w http.ResponseWriter, r *http.Request) {
	switch {
	case isWebSocket(r):
		http.Error(w, "not logged in", http.StatusUnauthorized)
	case r.Header.Get("HX-Request") == "true":
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusUnauthorized)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
	default:
		// A form post cannot be repeated after the login: start over.
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
}

func (a *auth) loginPage(w http.ResponseWriter, r *http.Request) {
	next := localPath(r.URL.Query().Get("next"))
	if _, err := a.session(r.Context(), r); err == nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	a.renderLogin(w, r, http.StatusOK, templates.LoginPage{Next: next})
}

func (a *auth) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	code, recovery := secondFactor(r.PostForm)
	page := templates.LoginPage{Next: localPath(r.PostForm.Get("next")), Username: r.PostForm.Get("username"), Recovery: recovery}
	token, _, err := a.accounts.Login(r.Context(), page.Username, r.PostForm.Get("password"), code, clientIP(r, a.site))
	switch {
	case errors.Is(err, panel.ErrBadLogin):
		page.Error = "Wrong username, password or code."
		a.renderLogin(w, r, http.StatusUnauthorized, page)
	case errors.Is(err, panel.ErrTooManyAttempts):
		page.Error = "Too many attempts: try again in a few minutes."
		a.renderLogin(w, r, http.StatusTooManyRequests, page)
	case err != nil:
		internalError(w, r, a.log, err)
	default:
		a.startSession(w, r, token, page.Next)
	}
}

// startSession gives the browser its new session's token and sends it to
// next, a local path.
func (a *auth) startSession(w http.ResponseWriter, r *http.Request, token, next string) {
	a.setCookie(w, token, int(panel.SessionMaxAge.Seconds()))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// secondFactor is the code form was sent with: the recovery code if one is
// filled in, else the app's. The panel tells the two apart itself; a form has
// a field for each because phones show a number pad for the app's.
func secondFactor(form url.Values) (code string, recovery bool) {
	if code := strings.TrimSpace(form.Get("recovery")); code != "" {
		return code, true
	}
	return form.Get("code"), false
}

func (a *auth) logout(w http.ResponseWriter, r *http.Request) {
	s, _ := sessionFrom(r.Context()) // require put it there
	if err := a.accounts.Logout(r.Context(), s); err != nil {
		internalError(w, r, a.log, err)
		return
	}
	a.setCookie(w, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// setCookie sets the session cookie to token for maxAge seconds, or
// deletes it when maxAge is negative.
func (a *auth) setCookie(w http.ResponseWriter, token string, maxAge int) {
	a.site.setCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: maxAge})
}

// setCookie sets c. JavaScript cannot read it, and browsers do not send it with
// requests other sites start, except plain links.
func (s Site) setCookie(w http.ResponseWriter, c *http.Cookie) {
	c.HttpOnly, c.SameSite, c.Secure = true, http.SameSiteLaxMode, s.behindProxy()
	http.SetCookie(w, c)
}

// renderLogin renders the login form with status, saying how to make the
// first admin while there is no user.
func (a *auth) renderLogin(w http.ResponseWriter, r *http.Request, status int, page templates.LoginPage) {
	has, err := a.accounts.HasUsers(r.Context())
	if err != nil {
		internalError(w, r, a.log, err)
		return
	}
	page.NoUsers = !has
	if _, ok := a.site.origin(r); ok { // elsewhere no provider could send the browser back
		list, err := a.accounts.ProviderButtons(r.Context())
		if err != nil {
			internalError(w, r, a.log, err)
			return
		}
		page.Providers = providerButtons(list, page.Next)
	}
	_, page.Passkeys = a.site.passkeyOrigin(r)
	render(w, r, a.log, status, templates.Login(page))
}

// localPath returns next if it is a path on this panel, else "/": the
// login form must never send the browser to another site, nor back to
// itself.
func localPath(next string) string {
	u, err := url.Parse(next)
	if err != nil || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, `\`) || u.Host != "" || u.Path == "/login" {
		return "/"
	}
	return next
}
