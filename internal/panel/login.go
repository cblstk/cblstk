package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
)

// SessionMaxAge is how long a session lasts at most after login; the
// session cookie lives as long.
const SessionMaxAge = 30 * 24 * time.Hour

// A session also ends sessionIdle after its last request. last_seen_at is
// written at most every seenEvery, so most requests only read.
const (
	sessionIdle = 7 * 24 * time.Hour
	seenEvery   = 5 * time.Minute
)

var (
	// ErrBadLogin is every failed login: a wrong or unknown username, a
	// wrong password or code, or a disabled account look the same.
	ErrBadLogin = errors.New("wrong username, password or code")
	// ErrTooManyAttempts means the login limiter refused the attempt.
	ErrTooManyAttempts = errors.New("too many attempts; try again in a few minutes")
	// ErrNoSession means a token names no live session.
	ErrNoSession = errors.New("not logged in")
	// ErrWrongPassword means the current password given to confirm an
	// account change is wrong.
	ErrWrongPassword = errors.New("wrong password")
	// ErrWrongCode means a TOTP code is wrong or was already used.
	ErrWrongCode = errors.New("wrong or already used code")
	// ErrTOTPOn means two-factor login is already on.
	ErrTOTPOn = errors.New("two-factor login is already on")
	// ErrTOTPOff means two-factor login is off.
	ErrTOTPOff = errors.New("two-factor login is off")
)

// Session is a logged-in user. The web layer gets one from Login or
// Session and passes it back for account changes.
type Session struct {
	User      User
	tokenHash string
}

// String names the session's user. It keeps the token hash out of logs and
// error messages, where fmt would otherwise print it.
func (s Session) String() string { return "session of " + s.User.Username }

// Actor is the session's user as the author of actions.
func (s Session) Actor() Actor { return Actor{UserID: s.User.ID, Admin: s.User.Admin} }

// credentials is what a login is checked against.
type credentials struct {
	user     User
	hash     string
	secret   string // TOTP secret, "" when off
	lastStep int64
}

// Login checks a username, password and, if the user has TOTP on, code,
// and starts a session. It returns the session's token, for the cookie;
// the database keeps only its hash. Every failure is ErrBadLogin and costs
// one password hash, so the answer and its timing tell nothing about which
// part was wrong or whether the user exists. clientIP feeds the limiter.
func (a *Accounts) Login(ctx context.Context, username, password, code, clientIP string) (string, Session, error) {
	name, valid := canonicalUsername(username)
	key, detail := name, name
	if !valid {
		// A malformed name is never stored or counted as itself: it may be a
		// password typed into the wrong field.
		key, detail = "", "(invalid)"
	}
	if !a.limiter.Allow(key, clientIP) {
		return "", Session{}, ErrTooManyAttempts
	}
	c, found, err := a.credentials(ctx, name, valid)
	if err != nil {
		return "", Session{}, fmt.Errorf("login: %w", err)
	}
	ok, err := a.checkLogin(ctx, c, found, password, code)
	if err != nil {
		return "", Session{}, fmt.Errorf("login: %w", err)
	}
	if !ok {
		if err := inTx(ctx, a.db, func(tx *sql.Tx) error {
			return audit(ctx, tx, Actor{UserID: c.user.ID}, "login_failed", detail)
		}); err != nil {
			return "", Session{}, fmt.Errorf("login: %w", err)
		}
		return "", Session{}, ErrBadLogin
	}
	token, err := a.startSession(ctx, c)
	if err != nil {
		return "", Session{}, fmt.Errorf("login: %w", err)
	}
	a.limiter.Succeeded(name)
	return token, Session{User: c.user, tokenHash: string(auth.HashToken(token))}, nil
}

// credentials loads user name's credentials; found is false for an unknown
// or malformed name.
func (a *Accounts) credentials(ctx context.Context, name string, valid bool) (credentials, bool, error) {
	if !valid {
		return credentials{}, false, nil
	}
	var c credentials
	err := a.db.QueryRowContext(ctx, `SELECT `+userColumns+`, password_hash, coalesce(totp_secret, ''), totp_last_step
		FROM users WHERE username = ?`, name).Scan(
		&c.user.ID, &c.user.Username, &c.user.Admin, &c.user.Disabled, &c.user.TOTP, &c.hash, &c.secret, &c.lastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return credentials{}, false, nil
	}
	return c, err == nil, err
}

// checkLogin reports whether password and code log c in. An unknown user
// is checked against a dummy hash, so it costs what a known one does.
func (a *Accounts) checkLogin(ctx context.Context, c credentials, found bool, password, code string) (bool, error) {
	if utf8.RuneCountInString(password) > auth.MaxPasswordLength {
		return false, nil // never hash arbitrarily long input
	}
	hash := c.hash
	if !found {
		hash = a.dummy
	}
	ok, err := a.hasher.Verify(ctx, hash, password)
	if err != nil || !ok || !found || c.user.Disabled {
		return false, err
	}
	if !c.user.TOTP {
		return true, nil
	}
	err = a.useCode(ctx, c.user.ID, c.secret, c.lastStep, code, keepStep)
	if errors.Is(err, ErrWrongCode) {
		return false, nil
	}
	return err == nil, err
}

// keepStep is useCode's update for a code that only confirms an action:
// it records the code's step, so the code cannot be used again.
const keepStep = `UPDATE users SET totp_last_step = ?2 WHERE id = ?1 AND totp_last_step < ?2`

// useCode checks code against user id's secret and, if it is valid and
// newer than lastStep, runs update with ?1 the user and ?2 the code's
// step. update must change the row only while totp_last_step < ?2: two
// requests with one code then cannot both succeed, since only the first
// changes a row. A wrong or already used code is ErrWrongCode.
func (a *Accounts) useCode(ctx context.Context, id int64, stored string, lastStep int64, code, update string) error {
	secret, err := auth.ParseTOTPSecret(stored)
	if err != nil {
		return fmt.Errorf("user %d: stored %w", id, err)
	}
	step, ok := auth.VerifyTOTP(secret, code, a.now(), lastStep)
	if !ok {
		return ErrWrongCode
	}
	res, err := a.db.ExecContext(ctx, update, id, step)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrWrongCode
	}
	return nil
}

// startSession stores a new session for c's user and returns its token. It
// first deletes every expired session, so the table holds only live ones.
// The session is stored only if the password hash checked is still the
// user's and the user is still enabled: a reset or disable that ran during
// the check ends the user's sessions, and this login must not outlive it.
func (a *Accounts) startSession(ctx context.Context, c credentials) (string, error) {
	token := auth.NewToken()
	now := a.now().UTC()
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR last_seen_at <= ?`,
			now.Format(timeFormat), now.Add(-sessionIdle).Format(timeFormat)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, created_at, last_seen_at, expires_at)
			SELECT ?, id, ?, ?, ? FROM users WHERE id = ? AND password_hash = ? AND disabled = 0`,
			auth.HashToken(token), now.Format(timeFormat), now.Format(timeFormat), now.Add(SessionMaxAge).Format(timeFormat),
			c.user.ID, c.hash)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, ErrBadLogin)
		}
		return audit(ctx, tx, Actor{UserID: c.user.ID}, "login", "")
	})
	return token, err
}

// Session returns the live session token names, with its user as stored
// now, or ErrNoSession: for an unknown, expired or malformed token, and
// for a disabled user. It notes the request for the idle timeout.
func (a *Accounts) Session(ctx context.Context, token string) (Session, error) {
	hash := auth.HashToken(token)
	now := a.now().UTC()
	var s Session
	var lastSeen string
	err := a.db.QueryRowContext(ctx, `SELECT `+userColumns+`, last_seen_at
		FROM sessions JOIN users ON users.id = sessions.user_id
		WHERE token_hash = ? AND disabled = 0 AND expires_at > ? AND last_seen_at > ?`,
		hash, now.Format(timeFormat), now.Add(-sessionIdle).Format(timeFormat)).Scan(
		&s.User.ID, &s.User.Username, &s.User.Admin, &s.User.Disabled, &s.User.TOTP, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, fmt.Errorf("session: %w", err)
	}
	if lastSeen <= now.Add(-seenEvery).Format(timeFormat) {
		if _, err := a.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
			now.Format(timeFormat), hash); err != nil {
			return Session{}, fmt.Errorf("session: %w", err)
		}
	}
	s.tokenHash = string(hash)
	return s, nil
}

// Logout ends session s.
func (a *Accounts) Logout(ctx context.Context, s Session) error {
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, []byte(s.tokenHash)); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "logout", "")
	})
	if err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	return nil
}

// ChangePassword sets s's user's password to next after checking current
// and, with two-factor login on, code, and ends the user's other sessions.
// next must follow auth.CheckPassword. Without the code check, changing
// the password to itself would clear the limiter's count of wrong codes,
// letting a stolen session and password guess codes without limit.
func (a *Accounts) ChangePassword(ctx context.Context, s Session, current, code, next string) error {
	if err := auth.CheckPassword(next); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	if err := a.checkPassword(ctx, s.User, current); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	if err := a.checkCode(ctx, s.User.ID, code); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	a.limiter.Succeeded(s.User.Username)
	hash, err := a.hasher.Hash(ctx, next)
	if err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, s.User.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`,
			s.User.ID, []byte(s.tokenHash)); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "password_change", "")
	})
	if err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	return nil
}

// EnableTOTP turns two-factor login on for s's user with secret, after
// checking the password and a code made with secret. The code's step is
// stored, so the set-up code cannot log in.
func (a *Accounts) EnableTOTP(ctx context.Context, s Session, password, secret, code string) error {
	parsed, err := auth.ParseTOTPSecret(secret)
	if err != nil {
		return fmt.Errorf("turn on TOTP: %w", err)
	}
	if err := a.checkPassword(ctx, s.User, password); err != nil {
		return fmt.Errorf("turn on TOTP: %w", err)
	}
	// With TOTP on, the code below is made with a secret the caller chose,
	// so it proves nothing: refuse before it can count as a success.
	if err := a.checkTOTPOff(ctx, s.User.ID); err != nil {
		return fmt.Errorf("turn on TOTP: %w", err)
	}
	step, ok := auth.VerifyTOTP(parsed, code, a.now(), 0)
	if !ok {
		return fmt.Errorf("turn on TOTP: %w", ErrWrongCode)
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE users SET totp_secret = ?, totp_last_step = ? WHERE id = ? AND totp_secret IS NULL`,
			parsed.String(), step, s.User.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrTOTPOn)
		}
		return audit(ctx, tx, s.Actor(), "totp_on", "")
	})
	if err != nil {
		return fmt.Errorf("turn on TOTP: %w", err)
	}
	a.limiter.Succeeded(s.User.Username) // only now has every factor passed
	return nil
}

// DisableTOTP turns two-factor login off for s's user, after checking the
// password and a current code.
func (a *Accounts) DisableTOTP(ctx context.Context, s Session, password, code string) error {
	if err := a.checkPassword(ctx, s.User, password); err != nil {
		return fmt.Errorf("turn off TOTP: %w", err)
	}
	stored, lastStep, err := a.storedTOTP(ctx, s.User.ID)
	if err != nil {
		return fmt.Errorf("turn off TOTP: %w", err)
	}
	if stored == "" {
		return fmt.Errorf("turn off TOTP: %w", ErrTOTPOff)
	}
	if err := a.useCode(ctx, s.User.ID, stored, lastStep, code,
		`UPDATE users SET totp_secret = NULL, totp_last_step = 0 WHERE id = ?1 AND totp_last_step < ?2`); err != nil {
		return fmt.Errorf("turn off TOTP: %w", err)
	}
	a.limiter.Succeeded(s.User.Username)
	if err := inTx(ctx, a.db, func(tx *sql.Tx) error { return audit(ctx, tx, s.Actor(), "totp_off", "") }); err != nil {
		return fmt.Errorf("turn off TOTP: %w", err)
	}
	return nil
}

// storedTOTP returns user id's TOTP secret, "" with two-factor login off,
// and the step of the last code used.
func (a *Accounts) storedTOTP(ctx context.Context, id int64) (secret string, lastStep int64, err error) {
	err = a.db.QueryRowContext(ctx, `SELECT coalesce(totp_secret, ''), totp_last_step FROM users WHERE id = ?`,
		id).Scan(&secret, &lastStep)
	return secret, lastStep, err
}

// checkTOTPOff returns ErrTOTPOn if user id has two-factor login on.
func (a *Accounts) checkTOTPOff(ctx context.Context, id int64) error {
	stored, _, err := a.storedTOTP(ctx, id)
	if err == nil && stored != "" {
		return ErrTOTPOn
	}
	return err
}

// checkCode confirms an account change with a current code, if user id
// has two-factor login on, and uses the code up.
func (a *Accounts) checkCode(ctx context.Context, id int64, code string) error {
	stored, lastStep, err := a.storedTOTP(ctx, id)
	if err != nil || stored == "" {
		return err
	}
	return a.useCode(ctx, id, stored, lastStep, code, keepStep)
}

// checkPassword confirms an account change with u's password. The checks
// count against the login limiter, so a stolen session cannot be used to
// guess the password faster than the login form allows. The caller calls
// Succeeded once every factor it asks for has passed.
func (a *Accounts) checkPassword(ctx context.Context, u User, password string) error {
	if !a.limiter.Allow(u.Username, "account:"+u.Username) {
		return ErrTooManyAttempts
	}
	var hash string
	if err := a.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		return err
	}
	if utf8.RuneCountInString(password) > auth.MaxPasswordLength {
		return ErrWrongPassword
	}
	ok, err := a.hasher.Verify(ctx, hash, password)
	if err != nil {
		return err
	}
	if !ok {
		return ErrWrongPassword
	}
	return nil
}
