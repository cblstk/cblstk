package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
)

// ProviderTimeout is how long a user has to log in at a provider.
const ProviderTimeout = 10 * time.Minute

var (
	// ErrProviderExpired means a browser came back from a provider with a login
	// that the panel doesn't know: too late, a second time, or begun in another
	// browser, in another session or at another provider.
	ErrProviderExpired = errors.New("the login with the provider has expired")
	// ErrNotLinked means that nobody here has linked the account that someone
	// logged in with at a provider, and that it makes none.
	ErrNotLinked = errors.New("no user has linked that account")
	// ErrLinked means the user has linked an account at that provider already.
	ErrLinked = errors.New("an account there is linked already")
	// ErrLinkTaken means another user has linked that account.
	ErrLinkTaken = errors.New("another user has linked that account")
	// ErrLinkNotFound means the user has linked no account at that provider.
	ErrLinkNotFound = errors.New("no account there is linked")
)

// ProviderLink is a login provider as a user sees it on the Security page.
type ProviderLink struct {
	Provider int64
	Name     string // the provider's
	Linked   bool
	As       string // what the user is called there
}

// ProviderButton is a login provider as the login page shows it, to anyone.
type ProviderButton struct {
	ID   int64
	Name string
}

// ToProvider sends a browser to a provider.
type ToProvider struct {
	Provider string // its name
	URL      string
	// Browser is what only this browser may bring back: the caller keeps it in
	// a cookie of ProviderTimeout, for FromProvider.
	Browser string
}

// FromProvider is what a browser brings back from a provider.
type FromProvider struct {
	Provider int64  // whose callback address it came to
	State    string // from that address
	Code     string // from that address; "" if the provider or the user refused
	Browser  string // from the cookie
}

// ProviderAnswer is what came of a login at a provider.
type ProviderAnswer struct {
	Provider string // its name, "" if the login is not known
	Linking  bool   // it was to link an account, not to log in
	Token    string // for the session cookie, after a login
	Session  Session
}

// atProvider is a login that has begun at a provider.
type atProvider struct {
	provider int64
	login    oidc.Login
	linker   Session // who links the account; none to log in
}

// ProviderButtons lists the providers that anyone may log in with, by name.
func (a *Accounts) ProviderButtons(ctx context.Context) ([]ProviderButton, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, name FROM oidc_providers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("provider buttons: %w", err)
	}
	defer rows.Close()
	var list []ProviderButton
	for rows.Next() {
		var b ProviderButton
		if err := rows.Scan(&b.ID, &b.Name); err != nil {
			return nil, fmt.Errorf("provider buttons: %w", err)
		}
		list = append(list, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("provider buttons: %w", err)
	}
	return list, nil
}

// ProviderLinks lists every login provider by name, with the account that s's
// user has linked there.
func (a *Accounts) ProviderLinks(ctx context.Context, s Session) ([]ProviderLink, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, oidc_providers.name, sub IS NOT NULL, coalesce(oidc_links.name, '')
		FROM oidc_providers LEFT JOIN oidc_links ON provider_id = id AND user_id = ? ORDER BY oidc_providers.name`, s.User.ID)
	if err != nil {
		return nil, fmt.Errorf("provider links: %w", err)
	}
	defer rows.Close()
	var list []ProviderLink
	for rows.Next() {
		var l ProviderLink
		if err := rows.Scan(&l.Provider, &l.Name, &l.Linked, &l.As); err != nil {
			return nil, fmt.Errorf("provider links: %w", err)
		}
		list = append(list, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("provider links: %w", err)
	}
	return list, nil
}

// BeginProviderLogin begins a login with a provider, which will send the
// browser back to callback; AnswerFromProvider takes it from there. Each call
// counts against clientIP in the limiter, and never against a username. That
// limits the answers too, since each needs a call of its own.
func (a *Accounts) BeginProviderLogin(ctx context.Context, provider int64, callback, clientIP string) (ToProvider, error) {
	if !a.limiter.AllowIP(clientIP) {
		return ToProvider{}, ErrTooManyAttempts
	}
	to, err := a.toProvider(ctx, &a.providerLogins, atProvider{provider: provider}, callback)
	if err != nil {
		return ToProvider{}, fmt.Errorf("begin login with provider %d: %w", provider, err)
	}
	return to, nil
}

// BeginLink checks the password and a code of s's user, and begins to link the
// account that they log in with at a provider, as BeginProviderLogin does.
func (a *Accounts) BeginLink(ctx context.Context, s Session, provider int64, password, code, callback string) (ToProvider, error) {
	if err := a.confirm(ctx, s, password, code); err != nil {
		return ToProvider{}, fmt.Errorf("begin link to provider %d: %w", provider, err)
	}
	to, err := a.toProvider(ctx, &a.providerLinks, atProvider{provider: provider, linker: s}, callback)
	if err != nil {
		return ToProvider{}, fmt.Errorf("begin link to provider %d: %w", provider, err)
	}
	return to, nil
}

// toProvider begins a login at begun's provider and keeps begun in waiting.
func (a *Accounts) toProvider(ctx context.Context, waiting *pending[atProvider], begun atProvider, callback string) (ToProvider, error) {
	p, name, err := a.loginProvider(ctx, begun.provider)
	if err != nil {
		return ToProvider{}, err
	}
	begun.login, err = a.oidc.Begin(ctx, p, callback)
	if err != nil {
		return ToProvider{}, err
	}
	now := a.now()
	waiting.put(begun.login.State, begun, now, now.Add(ProviderTimeout))
	return ToProvider{Provider: name, URL: begun.login.URL, Browser: begun.login.State}, nil
}

// AnswerFromProvider finishes what BeginProviderLogin or BeginLink began: it
// asks the provider who logged in, and starts a session for the user who linked
// that account, or links it to the user of current, the browser's session, if
// it has one. What a login began never links, nor the other way round.
//
// ErrProviderExpired and oidc.ErrUnavailable mean that the user may try again.
// ErrBadLogin means that nobody has proven who they are, or that they are
// disabled; its text says why, for the log.
func (a *Accounts) AnswerFromProvider(ctx context.Context, from FromProvider, current Session) (ProviderAnswer, error) {
	begun, linking, err := a.takeAnswer(from, current)
	if err != nil {
		return ProviderAnswer{Linking: linking}, err
	}
	p, name, err := a.loginProvider(ctx, begun.provider)
	if err != nil {
		return ProviderAnswer{Linking: linking}, fmt.Errorf("answer from provider %d: %w", begun.provider, err)
	}
	answer := ProviderAnswer{Provider: name, Linking: linking}
	if linking {
		err = a.finishLink(ctx, p, name, begun, from.Code)
	} else {
		answer.Token, answer.Session, err = a.finishLogin(ctx, p, name, begun, from.Code)
	}
	if err != nil {
		return answer, fmt.Errorf("answer from %s: %w", name, err)
	}
	return answer, nil
}

// takeAnswer returns the login that from answers, which is used up, and whether
// it is to link an account.
func (a *Accounts) takeAnswer(from FromProvider, current Session) (begun atProvider, linking bool, err error) {
	if from.State == "" || from.State != from.Browser {
		return atProvider{}, false, ErrProviderExpired // the other browser's login waits on
	}
	begun, linking = a.providerLinks.take(from.State, a.now())
	ok := linking
	if !linking {
		begun, ok = a.providerLogins.take(from.State, a.now())
	}
	if !ok || begun.provider != from.Provider || linking && begun.linker.tokenHash != current.tokenHash {
		return atProvider{}, linking, ErrProviderExpired
	}
	return begun, linking, nil
}

// finishLogin starts a session for the user who logged in at p, called name.
func (a *Accounts) finishLogin(ctx context.Context, p oidc.Provider, name string, begun atProvider, code string) (string, Session, error) {
	var u User
	var token string
	who, err := a.oidc.Finish(ctx, p, begun.login, code)
	if err == nil {
		u, err = a.userAt(ctx, begun.provider, name, who)
	}
	if err == nil {
		token, err = a.startSession(ctx, u, "provider "+name, stillLinked(u, begun.provider, who))
	}
	if err != nil {
		return "", Session{}, a.failedAtProvider(ctx, u, name, err)
	}
	return token, Session{User: u, tokenHash: string(auth.HashToken(token))}, nil
}

// failedAtProvider returns what a login with provider name failed with, given
// err. A refusal, unlike a failure of the provider's or ours, is noted in the
// audit log, with u if the user is known.
func (a *Accounts) failedAtProvider(ctx context.Context, u User, name string, err error) error {
	if errors.Is(err, oidc.ErrRefused) {
		err = fmt.Errorf("%w: %v", ErrBadLogin, err)
	}
	is := func(refusal error) bool { return errors.Is(err, refusal) }
	if !slices.ContainsFunc([]error{ErrBadLogin, ErrNotLinked, ErrUsernameTaken, ErrInvalidUsername}, is) {
		return err
	}
	if auditErr := inTx(ctx, a.db, func(tx *sql.Tx) error {
		return audit(ctx, tx, Actor{UserID: u.ID}, "login_failed", "provider "+name)
	}); auditErr != nil {
		return auditErr
	}
	return err
}

// stillLinked is the proof of a login with a provider: the user's link to who
// is still there. It notes what they are called there now.
func stillLinked(u User, provider int64, who oidc.Identity) proof {
	return func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE oidc_links SET name = ? WHERE user_id = ? AND provider_id = ? AND sub = ?`,
			nameThere(who), u.ID, provider, who.Subject)
		return oneRow(res, err, ErrBadLogin)
	}
}

// userAt returns the user who has linked who at provider, called name. If
// nobody has and the provider makes accounts, it makes one.
func (a *Accounts) userAt(ctx context.Context, provider int64, name string, who oidc.Identity) (User, error) {
	var u User
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		var err error
		u, err = scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users JOIN oidc_links ON user_id = users.id
			WHERE provider_id = ? AND sub = ?`, provider, who.Subject))
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var makes bool
		err = tx.QueryRowContext(ctx, `SELECT make_accounts FROM oidc_providers WHERE id = ?`, provider).Scan(&makes)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrProviderNotFound
		case err != nil:
			return err
		case !makes:
			return ErrNotLinked
		}
		u, err = a.makeAccount(ctx, tx, provider, name, who)
		return err
	})
	return u, err
}

// makeAccount makes an account for who at provider, called name: no admin,
// without a role on any server and without a password. Its username is the one
// there, but never someone's here: that is ErrUsernameTaken.
func (a *Accounts) makeAccount(ctx context.Context, tx *sql.Tx, provider int64, name string, who oidc.Identity) (User, error) {
	username, ok := canonicalUsername(who.Username[:min(len(who.Username), maxUsername)])
	if !ok {
		return User{}, ErrInvalidUsername
	}
	u := User{Username: username, NoPassword: true}
	if err := insertUser(ctx, tx, &u, a.dummy); err != nil {
		return User{}, err
	}
	if err := insertLink(ctx, tx, u.ID, provider, who); err != nil {
		return User{}, err
	}
	return u, audit(ctx, tx, Actor{UserID: u.ID}, "user_add", username+", by provider "+name)
}

// finishLink links the account that someone logged in with at p, called name,
// to the user who asked for it, if their session is still live: a reset that
// ended it has removed the user's links, and none may come after it.
func (a *Accounts) finishLink(ctx context.Context, p oidc.Provider, name string, begun atProvider, code string) error {
	who, err := a.oidc.Finish(ctx, p, begun.login, code)
	if err != nil {
		return err
	}
	s := begun.linker
	return inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := mayLink(ctx, tx, s, begun.provider, who); err != nil {
			return err
		}
		if err := insertLink(ctx, tx, s.User.ID, begun.provider, who); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "link_add", name+": "+nameThere(who))
	})
}

// mayLink is why who at provider can't be linked to s's user, if they can't.
func mayLink(ctx context.Context, tx *sql.Tx, s Session, provider int64, who oidc.Identity) error {
	var live, linked, taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE token_hash = ?1),
		EXISTS (SELECT 1 FROM oidc_links WHERE provider_id = ?2 AND user_id = ?3),
		EXISTS (SELECT 1 FROM oidc_links WHERE provider_id = ?2 AND sub = ?4)`,
		[]byte(s.tokenHash), provider, s.User.ID, who.Subject).Scan(&live, &linked, &taken); err != nil {
		return err
	}
	switch {
	case !live:
		return ErrNoSession
	case linked:
		return ErrLinked
	case taken:
		return ErrLinkTaken
	}
	return nil
}

func insertLink(ctx context.Context, tx *sql.Tx, user, provider int64, who oidc.Identity) error {
	return exec(ctx, tx, `INSERT INTO oidc_links (user_id, provider_id, sub, name) VALUES (?, ?, ?, ?)`,
		user, provider, who.Subject, nameThere(who))
}

// nameThere is what to call who, as far as it can be shown.
func nameThere(who oidc.Identity) string {
	printable := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, who.Username)
	runes := []rune(printable)
	return string(runes[:min(len(runes), maxDisplayName)])
}

// Unlink removes the link of s's user to a provider, after checking the
// password and a code, and ends the user's other sessions: whoever holds the
// account there may have started them.
func (a *Accounts) Unlink(ctx context.Context, s Session, provider int64, password, code string) error {
	if err := a.confirm(ctx, s, password, code); err != nil {
		return fmt.Errorf("unlink provider %d: %w", provider, err)
	}
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `DELETE FROM oidc_links WHERE user_id = ? AND provider_id = ?
			RETURNING (SELECT oidc_providers.name FROM oidc_providers WHERE id = provider_id)`, s.User.ID, provider).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLinkNotFound
		}
		if err != nil {
			return err
		}
		if err := endOtherSessions(ctx, tx, s); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "link_remove", name)
	})
	if err != nil {
		return fmt.Errorf("unlink provider %d: %w", provider, err)
	}
	return nil
}
