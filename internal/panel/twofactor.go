package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"git.h0stb3rry.org/cblstk/cblstk/internal/auth"
)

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
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := a.useCode(ctx, tx, s.User.ID, code); err != nil {
			return err
		}
		if err := removeTOTP(ctx, tx, s.User.ID); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "totp_off", "")
	})
	if err != nil {
		return fmt.Errorf("turn off TOTP: %w", err)
	}
	a.limiter.Succeeded(s.User.Username)
	return nil
}

// removeTOTP turns two-factor login off for user id.
func removeTOTP(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE users SET totp_secret = NULL, totp_last_step = 0 WHERE id = ?`, id)
	return err
}

// checkTOTPOff returns ErrTOTPOn if user id has two-factor login on.
func (a *Accounts) checkTOTPOff(ctx context.Context, id int64) error {
	var on bool
	err := a.db.QueryRowContext(ctx, `SELECT totp_secret IS NOT NULL FROM users WHERE id = ?`, id).Scan(&on)
	if err == nil && on {
		return ErrTOTPOn
	}
	return err
}

// checkCode checks code and uses it up, if user id has two-factor login
// on; with it off, any code will do.
func (a *Accounts) checkCode(ctx context.Context, id int64, code string) error {
	err := inTx(ctx, a.db, func(tx *sql.Tx) error { return a.useCode(ctx, tx, id, code) })
	if errors.Is(err, ErrTOTPOff) {
		return nil
	}
	return err
}

// useCode checks code against user id's secret and uses it up, by storing
// its step. The transaction holds the write lock from its start, so two
// requests with one code cannot both succeed. A wrong or already used code
// is ErrWrongCode; with two-factor login off, any code is ErrTOTPOff.
func (a *Accounts) useCode(ctx context.Context, tx *sql.Tx, id int64, code string) error {
	var stored string
	var lastStep int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(totp_secret, ''), totp_last_step FROM users WHERE id = ?`,
		id).Scan(&stored, &lastStep); err != nil {
		return err
	}
	if stored == "" {
		return ErrTOTPOff
	}
	secret, err := auth.ParseTOTPSecret(stored)
	if err != nil {
		return fmt.Errorf("user %d: stored %w", id, err)
	}
	step, ok := auth.VerifyTOTP(secret, code, a.now(), lastStep)
	if !ok {
		return ErrWrongCode
	}
	_, err = tx.ExecContext(ctx, `UPDATE users SET totp_last_step = ? WHERE id = ?`, step, id)
	return err
}
