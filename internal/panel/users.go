package panel

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
)

var (
	// ErrUserNotFound means the panel has no user with that id or name.
	ErrUserNotFound = errors.New("user not found")
	// ErrInvalidUsername means a username breaks the naming rules.
	ErrInvalidUsername = errors.New("invalid username: use 1 to 32 of a-z, 0-9, _, . and -, starting with a letter or digit")
	// ErrUsernameTaken means another user already has that name, in any case.
	ErrUsernameTaken = errors.New("username already taken")
	// ErrForbidden means the actor may not do this.
	ErrForbidden = errors.New("permission denied")
	// ErrLastAdmin means the change would leave the panel without an
	// enabled admin.
	ErrLastAdmin = errors.New("the panel needs at least one enabled admin")
	// ErrSelf means an admin tried to disable themselves or drop their own
	// admin role.
	ErrSelf = errors.New("admins cannot disable themselves or remove their own admin role")
)

// Actor is who asks for an action: a logged-in user, or CLI.
type Actor struct {
	UserID int64 // 0 for CLI
	Admin  bool
}

// CLI is the command line. It has the database file, so it may do what an
// admin may; its audit rows have no user.
var CLI = Actor{Admin: true}

// User is an account as the panel shows it; the password hash and TOTP
// secret never leave the panel.
type User struct {
	ID       int64
	Username string // lower case
	Admin    bool
	Disabled bool
	TOTP     bool // two-factor login is on
	// NoPassword: a login provider's login made the account, and no admin has
	// given it a password since. It can't confirm any change to itself.
	NoPassword bool
}

// usernamePattern is a canonical username: lower case, so that a name
// typed in any case finds the same account. It has at most maxUsername bytes.
var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

const maxUsername = 32

// canonicalUsername returns name in lower case and whether it is a valid
// username.
func canonicalUsername(name string) (string, bool) {
	name = strings.ToLower(name)
	return name, usernamePattern.MatchString(name)
}

// Accounts manages users and their logins. Like Store, it never talks to
// a node, so the CLI can use it while cblstk all runs.
type Accounts struct {
	db      *sql.DB
	hasher  *auth.Hasher
	limiter *auth.Limiter
	now     func() time.Time
	// passkeyLogins and newPasskeys wait for a browser's answer, by challenge.
	passkeyLogins pending[auth.PasskeyRequest]
	newPasskeys   pending[newPasskey]
	oidc          oidc.Client
	// providerLogins and providerLinks wait for a browser to come back from a
	// login provider, by state.
	providerLogins pending[atProvider]
	providerLinks  pending[atProvider]
	// dummy is the hash an unknown username is checked against: a valid
	// hash with the default parameters, so it costs what a real one does.
	// Nobody knows its password, so an account without one gets it too.
	dummy string
}

// hashSlots is how many password hashes run at once (64 MiB each).
const hashSlots = 2

// NewAccounts returns the accounts stored in database.
func NewAccounts(ctx context.Context, database *sql.DB) (*Accounts, error) {
	a := &Accounts{db: database, hasher: auth.NewHasher(hashSlots), limiter: auth.NewLimiter(), now: time.Now}
	dummy, err := a.hasher.Hash(ctx, rand.Text())
	if err != nil {
		return nil, fmt.Errorf("accounts: %w", err)
	}
	a.dummy = dummy
	return a, nil
}

// userColumns are what User.fields reads, of the table users.
const userColumns = `users.id, username, is_admin, disabled, totp_secret IS NOT NULL, has_password = 0`

// fields are where to scan userColumns to.
func (u *User) fields() []any {
	return []any{&u.ID, &u.Username, &u.Admin, &u.Disabled, &u.TOTP, &u.NoPassword}
}

// Users lists every user by name. Admins only.
func (a *Accounts) Users(ctx context.Context, by Actor) ([]User, error) {
	if !by.Admin {
		return nil, fmt.Errorf("list users: %w", ErrForbidden)
	}
	rows, err := a.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY username`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	var list []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		list = append(list, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return list, nil
}

// HasUsers reports whether the panel has any user, disabled ones
// included. Anyone may ask: the login page uses it to explain how to make
// the first admin.
func (a *Accounts) HasUsers(ctx context.Context) (bool, error) {
	var has bool
	if err := a.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&has); err != nil {
		return false, fmt.Errorf("has users: %w", err)
	}
	return has, nil
}

// UserByName returns the user called name, in any case. Admins only.
func (a *Accounts) UserByName(ctx context.Context, by Actor, name string) (User, error) {
	if !by.Admin {
		return User{}, fmt.Errorf("user %q: %w", name, ErrForbidden)
	}
	name, _ = canonicalUsername(name)
	u, err := scanUser(a.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, fmt.Errorf("user %q: %w", name, ErrUserNotFound)
	}
	if err != nil {
		return User{}, fmt.Errorf("user %q: %w", name, err)
	}
	return u, nil
}

// CreateUser adds a user called name, lower-cased, with a generated
// password, which it returns: the only time anyone sees it. Admins only.
func (a *Accounts) CreateUser(ctx context.Context, by Actor, name string, admin bool) (User, string, error) {
	if !by.Admin {
		return User{}, "", fmt.Errorf("add user: %w", ErrForbidden)
	}
	name, ok := canonicalUsername(name)
	if !ok {
		return User{}, "", fmt.Errorf("add user %q: %w", name, ErrInvalidUsername)
	}
	password, hash, err := a.newPassword(ctx)
	if err != nil {
		return User{}, "", fmt.Errorf("add user %s: %w", name, err)
	}
	u := User{Username: name, Admin: admin}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := insertUser(ctx, tx, &u, hash); err != nil {
			return err
		}
		return audit(ctx, tx, by, "user_add", name)
	})
	if err != nil {
		return User{}, "", fmt.Errorf("add user %s: %w", name, err)
	}
	return u, password, nil
}

// insertUser stores u, whose username is canonical, with the hash of its
// password, and gives it an id. If the username is another user's, that is
// ErrUsernameTaken.
func insertUser(ctx context.Context, tx *sql.Tx, u *User, hash string) error {
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE username = ?)`, u.Username).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrUsernameTaken
	}
	return tx.QueryRowContext(ctx, `INSERT INTO users (username, password_hash, is_admin, has_password) VALUES (?, ?, ?, ?) RETURNING id`,
		u.Username, hash, u.Admin, !u.NoPassword).Scan(&u.ID)
}

// ResetPassword gives user id a new generated password, which it returns,
// removes the user's passkeys, links to login providers and browsers that get
// alerts, and ends all of their sessions, so that nobody stays in by an old
// way. Only an account that had no password keeps its link: it may be all its
// user has. Admins only.
func (a *Accounts) ResetPassword(ctx context.Context, by Actor, id int64) (string, error) {
	if !by.Admin { // before hashing, which takes 64 MiB and a slot logins share
		return "", fmt.Errorf("reset password of user %d: %w", id, ErrForbidden)
	}
	password, hash, err := a.newPassword(ctx)
	if err != nil {
		return "", fmt.Errorf("reset password of user %d: %w", id, err)
	}
	err = a.change(ctx, by, id, "reset password", func(tx *sql.Tx, u User) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, has_password = 1 WHERE id = ?`, hash, id); err != nil {
			return err
		}
		if err := closeOldWays(ctx, tx, u); err != nil {
			return err
		}
		return audit(ctx, tx, by, "password_reset", u.Username)
	})
	if err != nil {
		return "", err
	}
	return password, nil
}

// closeOldWays removes what whoever was in u's account may have left there.
func closeOldWays(ctx context.Context, tx *sql.Tx, u User) error {
	return errors.Join(
		exec(ctx, tx, `DELETE FROM passkeys WHERE user_id = ?`, u.ID),
		exec(ctx, tx, `DELETE FROM oidc_links WHERE user_id = ? AND NOT ?`, u.ID, u.NoPassword),
		exec(ctx, tx, `DELETE FROM push_browsers WHERE user_id = ?`, u.ID),
		endSessions(ctx, tx, u.ID),
	)
}

// ResetTOTP turns two-factor login off for user id, for a user who lost
// their authenticator, and ends all of the user's sessions: whoever holds
// one may be who has the authenticator now. Admins only.
func (a *Accounts) ResetTOTP(ctx context.Context, by Actor, id int64) error {
	return a.change(ctx, by, id, "reset TOTP", func(tx *sql.Tx, u User) error {
		if err := removeTOTP(ctx, tx, id); err != nil {
			return err
		}
		if err := endSessions(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, by, "totp_reset", u.Username)
	})
}

// SetDisabled disables or enables user id. A disabled user cannot log in,
// and disabling ends all of the user's sessions. An admin cannot disable
// themselves or the last enabled admin. Admins only.
func (a *Accounts) SetDisabled(ctx context.Context, by Actor, id int64, disabled bool) error {
	action := map[bool]string{true: "user_disable", false: "user_enable"}[disabled]
	return a.change(ctx, by, id, strings.ReplaceAll(action, "_", " "), func(tx *sql.Tx, u User) error {
		if disabled {
			if err := keepAnAdmin(ctx, tx, by, u); err != nil {
				return err
			}
			if err := endSessions(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, disabled, id); err != nil {
			return err
		}
		return audit(ctx, tx, by, action, u.Username)
	})
}

// SetAdmin makes user id an admin or takes the role away. Taking it away
// ends all of the user's sessions, since an open console keeps the rights
// it connected with. An admin cannot drop their own role or the last
// enabled admin's. Admins only.
func (a *Accounts) SetAdmin(ctx context.Context, by Actor, id int64, admin bool) error {
	action := map[bool]string{true: "admin_grant", false: "admin_revoke"}[admin]
	return a.change(ctx, by, id, strings.ReplaceAll(action, "_", " "), func(tx *sql.Tx, u User) error {
		if !admin {
			if err := keepAnAdmin(ctx, tx, by, u); err != nil {
				return err
			}
			if err := endSessions(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET is_admin = ? WHERE id = ?`, admin, id); err != nil {
			return err
		}
		return audit(ctx, tx, by, action, u.Username)
	})
}

// change runs fn on user id in one transaction, for an admin only. The
// transaction takes the write lock at once, so checks such as keepAnAdmin
// see no concurrent change.
func (a *Accounts) change(ctx context.Context, by Actor, id int64, what string, fn func(*sql.Tx, User) error) error {
	if !by.Admin {
		return fmt.Errorf("%s of user %d: %w", what, id, ErrForbidden)
	}
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		u, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		return fn(tx, u)
	})
	if err != nil {
		return fmt.Errorf("%s of user %d: %w", what, id, err)
	}
	return nil
}

// newPassword generates a password and its hash: 26 characters of base32,
// 128 bits.
func (a *Accounts) newPassword(ctx context.Context) (password, hash string, err error) {
	password = rand.Text()
	hash, err = a.hasher.Hash(ctx, password)
	return password, hash, err
}

// keepAnAdmin refuses to take u out of the enabled admins if by is u or u
// is the last one.
func keepAnAdmin(ctx context.Context, tx *sql.Tx, by Actor, u User) error {
	if by.UserID == u.ID {
		return ErrSelf
	}
	if !u.Admin || u.Disabled {
		return nil
	}
	var others int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE is_admin = 1 AND disabled = 0 AND id != ?`, u.ID).Scan(&others); err != nil {
		return err
	}
	if others == 0 {
		return ErrLastAdmin
	}
	return nil
}

// endSessions logs user id out everywhere.
func endSessions(ctx context.Context, tx *sql.Tx, id int64) error {
	return exec(ctx, tx, `DELETE FROM sessions WHERE user_id = ?`, id)
}

// endOtherSessions logs s's user out everywhere but in s.
func endOtherSessions(ctx context.Context, tx *sql.Tx, s Session) error {
	return exec(ctx, tx, `DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, s.User.ID, []byte(s.tokenHash))
}

// audit records that by did action, on no server; detail names what it
// was done to.
func audit(ctx context.Context, tx *sql.Tx, by Actor, action, detail string) error {
	return auditOn(ctx, tx, by, 0, action, detail)
}

// auditOn records that by did action on server id.
func auditOn(ctx context.Context, tx *sql.Tx, by Actor, serverID int64, action, detail string) error {
	var user, server any // NULL for the command line and for no server
	if by.UserID != 0 {
		user = by.UserID
	}
	if serverID != 0 {
		server = serverID
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_log (user_id, server_id, action, detail) VALUES (?, ?, ?, ?)`,
		user, server, action, detail)
	return err
}

// exec runs a statement that may change any number of rows.
func exec(ctx context.Context, db execer, query string, args ...any) error {
	_, err := db.ExecContext(ctx, query, args...)
	return err
}

// eachRow calls do, which scans, with every row that query finds.
func eachRow(ctx context.Context, db *sql.DB, query string, do func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := do(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// oneRow is the error of a statement, given its results, that must change one
// row; none is returned if it changed none.
func oneRow(res sql.Result, err, none error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, none)
	}
	return nil
}

// inTx runs fn in a transaction and commits it if fn succeeds.
func inTx(ctx context.Context, database *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func scanUser(row interface{ Scan(dest ...any) error }) (User, error) {
	var u User
	err := row.Scan(u.fields()...)
	return u, err
}
