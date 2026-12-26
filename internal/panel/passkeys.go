package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
)

var (
	// ErrPasskeyExpired means a browser answered a request that the panel
	// doesn't know: too late, a second time, or from another session.
	ErrPasskeyExpired = errors.New("the passkey request has expired")
	// ErrPasskeyKnown means the passkey was added before.
	ErrPasskeyKnown = errors.New("passkey already added")
	// ErrPasskeyNotFound means the user has no passkey with that id.
	ErrPasskeyNotFound = errors.New("passkey not found")
	// ErrPasskeyName means a passkey's name is empty, too long or holds
	// something that doesn't print.
	ErrPasskeyName = errors.New("invalid passkey name: use 1 to 64 characters")
)

const maxPasskeyName = 64 // characters

// Passkey is one of a user's passkeys, as the Account page lists it.
type Passkey struct {
	ID       int64
	Name     string
	Added    time.Time
	LastUsed time.Time // zero if never
}

// newPasskey is a request for a new passkey, for the session that made it.
type newPasskey struct {
	request   auth.PasskeyRequest
	name      string
	tokenHash string
}

// BeginPasskeyLogin returns the options with which a browser at site asks its
// user for a passkey; PasskeyLogin takes the answer. Each call counts against
// clientIP in the limiter, and never against a username. That limits the
// answers too, since each needs a call of its own.
func (a *Accounts) BeginPasskeyLogin(site auth.PasskeyOrigin, clientIP string) (string, error) {
	if !a.limiter.AllowIP(clientIP) {
		return "", ErrTooManyAttempts
	}
	request, err := site.PasskeyLogin()
	if err != nil {
		return "", err
	}
	now := a.now()
	a.passkeyLogins.put(request.Challenge(), request, now, now.Add(auth.PasskeyTimeout))
	return request.Options, nil
}

// PasskeyLogin checks a browser's answer to BeginPasskeyLogin and starts a
// session, as Login does. A passkey has asked for a PIN or a fingerprint
// itself, so it needs no code. ErrPasskeyExpired means that the user may try
// again, and ErrBadLogin is every other failure; its text says why, for the
// log.
func (a *Accounts) PasskeyLogin(ctx context.Context, answer []byte) (string, Session, error) {
	parsed, err := auth.ParsePasskeyLogin(answer)
	if err != nil {
		// Not audited: it answers no challenge, so the limiter hasn't counted it.
		return "", Session{}, fmt.Errorf("%w: %v", ErrBadLogin, err)
	}
	key, err := a.checkPasskey(ctx, parsed)
	if errors.Is(err, auth.ErrBadPasskey) {
		if err := inTx(ctx, a.db, func(tx *sql.Tx) error {
			return audit(ctx, tx, Actor{UserID: key.user.ID}, "login_failed", "passkey")
		}); err != nil {
			return "", Session{}, fmt.Errorf("passkey login: %w", err)
		}
		return "", Session{}, fmt.Errorf("%w: %v", ErrBadLogin, err)
	}
	if err != nil {
		return "", Session{}, fmt.Errorf("passkey login: %w", err)
	}
	token, err := a.startSession(ctx, key.user, "passkey "+key.name, key.use(a.now()))
	if err != nil {
		return "", Session{}, fmt.Errorf("passkey login: %w", err)
	}
	return token, Session{User: key.user, tokenHash: string(auth.HashToken(token))}, nil
}

// checkedPasskey is a stored passkey that a login was signed with.
type checkedPasskey struct {
	id      int64
	name    string
	user    User
	counted uint32 // the counter as stored
	counter uint32 // and as the login had it
}

// checkPasskey returns the passkey that answer is signed with. Its request is
// used up, whatever comes of it. An answer that proves nothing is
// auth.ErrBadPasskey, with the passkey's user if it claims a known passkey.
func (a *Accounts) checkPasskey(ctx context.Context, answer auth.PasskeyLoginAnswer) (checkedPasskey, error) {
	request, ok := a.passkeyLogins.take(answer.Challenge(), a.now())
	if !ok {
		return checkedPasskey{}, ErrPasskeyExpired
	}
	var found checkedPasskey
	stored := auth.Passkey{CredentialID: answer.CredentialID()}
	u := &found.user
	err := a.db.QueryRowContext(ctx, `SELECT passkeys.id, name, public_key, sign_count, backup_eligible,
		users.id, username, is_admin, disabled, totp_secret IS NOT NULL
		FROM passkeys JOIN users ON users.id = user_id WHERE credential_id = ?`, stored.CredentialID).Scan(
		&found.id, &found.name, &stored.PublicKey, &stored.Counter, &stored.Synced,
		&u.ID, &u.Username, &u.Admin, &u.Disabled, &u.TOTP)
	if errors.Is(err, sql.ErrNoRows) {
		return checkedPasskey{}, fmt.Errorf("%w: it is not known", auth.ErrBadPasskey)
	}
	if err != nil {
		return checkedPasskey{}, err
	}
	if u.Disabled {
		return found, fmt.Errorf("%w: its user is disabled", auth.ErrBadPasskey)
	}
	found.counted = stored.Counter
	found.counter, err = request.CheckLogin(answer, u.ID, stored)
	return found, err
}

// use notes a login with k at now, in the transaction that starts its
// session: a passkey that was removed, or used, since it was checked is
// ErrBadLogin.
func (k checkedPasskey) use(now time.Time) proof {
	return func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE passkeys SET sign_count = ?, last_used_at = ? WHERE id = ? AND sign_count = ?`,
			k.counter, now.UTC().Format(timeFormat), k.id, k.counted)
		return oneRow(res, err, ErrBadLogin)
	}
}

// BeginPasskey checks the password and a code, and returns the options with
// which a browser at site makes a new passkey for s's user; AddPasskey takes
// the answer. name is what the user calls it.
func (a *Accounts) BeginPasskey(ctx context.Context, s Session, site auth.PasskeyOrigin, password, code, name string) (string, error) {
	name, ok := passkeyName(name)
	if !ok {
		return "", fmt.Errorf("new passkey: %w", ErrPasskeyName)
	}
	if err := a.confirm(ctx, s, password, code); err != nil {
		return "", fmt.Errorf("new passkey: %w", err)
	}
	known, err := a.credentialIDs(ctx, s.User.ID)
	if err != nil {
		return "", fmt.Errorf("new passkey: %w", err)
	}
	request, err := site.NewPasskey(s.User.ID, s.User.Username, known)
	if err != nil {
		return "", err
	}
	now := a.now()
	a.newPasskeys.put(request.Challenge(), newPasskey{request: request, name: name, tokenHash: s.tokenHash},
		now, now.Add(auth.PasskeyTimeout))
	return request.Options, nil
}

// passkeyName returns name without spaces around it, and whether it can be a
// passkey's.
func passkeyName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	unprintable := func(r rune) bool { return !unicode.IsPrint(r) }
	n := utf8.RuneCountInString(name)
	return name, utf8.ValidString(name) && n > 0 && n <= maxPasskeyName && !strings.ContainsFunc(name, unprintable)
}

func (a *Accounts) credentialIDs(ctx context.Context, user int64) ([][]byte, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT credential_id FROM passkeys WHERE user_id = ?`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids [][]byte
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// AddPasskey stores the new passkey in a browser's answer to BeginPasskey, for
// the session that asked for it. An answer that isn't one is
// auth.ErrBadPasskey.
func (a *Accounts) AddPasskey(ctx context.Context, s Session, data []byte) error {
	answer, err := auth.ParseNewPasskey(data)
	if err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	asked, ok := a.newPasskeys.take(answer.Challenge(), a.now())
	if !ok || asked.tokenHash != s.tokenHash {
		return fmt.Errorf("add passkey: %w", ErrPasskeyExpired)
	}
	key, err := asked.request.CheckNew(answer)
	if err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := storePasskey(ctx, tx, s, asked.name, key, a.now()); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "passkey_add", asked.name)
	})
	if err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	return nil
}

// storePasskey stores key for s's user if s is still live: a reset that ended
// the session has removed the user's passkeys, and none may come after it.
func storePasskey(ctx context.Context, tx *sql.Tx, s Session, name string, key auth.Passkey, now time.Time) error {
	var known, live bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM passkeys WHERE credential_id = ?),
		EXISTS (SELECT 1 FROM sessions WHERE token_hash = ?)`, key.CredentialID, []byte(s.tokenHash)).Scan(&known, &live); err != nil {
		return err
	}
	switch {
	case !live:
		return ErrNoSession
	case known:
		return ErrPasskeyKnown
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO passkeys
		(user_id, name, credential_id, public_key, sign_count, backup_eligible, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.User.ID, name, key.CredentialID, key.PublicKey, key.Counter, key.Synced, now.UTC().Format(timeFormat))
	return err
}

// Passkeys lists the passkeys of s's user, the oldest first.
func (a *Accounts) Passkeys(ctx context.Context, s Session) ([]Passkey, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT id, name, created_at, coalesce(last_used_at, '') FROM passkeys
		WHERE user_id = ? ORDER BY id`, s.User.ID)
	if err != nil {
		return nil, fmt.Errorf("passkeys: %w", err)
	}
	defer rows.Close()
	var list []Passkey
	for rows.Next() {
		var k Passkey
		var added, used string
		if err := rows.Scan(&k.ID, &k.Name, &added, &used); err != nil {
			return nil, fmt.Errorf("passkeys: %w", err)
		}
		k.Added, _ = time.Parse(timeFormat, added) // both written by this file
		k.LastUsed, _ = time.Parse(timeFormat, used)
		list = append(list, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("passkeys: %w", err)
	}
	return list, nil
}

// RemovePasskey removes passkey id of s's user, after checking the password
// and a code, and ends the user's other sessions: whoever holds the passkey
// may have started them.
func (a *Accounts) RemovePasskey(ctx context.Context, s Session, id int64, password, code string) error {
	if err := a.confirm(ctx, s, password, code); err != nil {
		return fmt.Errorf("remove passkey: %w", err)
	}
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ? RETURNING name`, id, s.User.ID).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPasskeyNotFound
		}
		if err != nil {
			return err
		}
		if err := endOtherSessions(ctx, tx, s); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "passkey_remove", name)
	})
	if err != nil {
		return fmt.Errorf("remove passkey: %w", err)
	}
	return nil
}
