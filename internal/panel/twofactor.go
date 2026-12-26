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
// stored, so the set-up code cannot log in. It returns the user's recovery
// codes: the only time anyone sees them.
func (a *Accounts) EnableTOTP(ctx context.Context, s Session, password, secret, code string) ([]string, error) {
	parsed, err := auth.ParseTOTPSecret(secret)
	if err != nil {
		return nil, fmt.Errorf("turn on TOTP: %w", err)
	}
	if err := a.checkPassword(ctx, s.User, password); err != nil {
		return nil, fmt.Errorf("turn on TOTP: %w", err)
	}
	// With TOTP on, the code below is made with a secret the caller chose,
	// so it proves nothing: refuse before it can count as a success.
	if err := a.checkTOTPOff(ctx, s.User.ID); err != nil {
		return nil, fmt.Errorf("turn on TOTP: %w", err)
	}
	step, ok := auth.VerifyTOTP(parsed, code, a.now(), 0)
	if !ok {
		return nil, fmt.Errorf("turn on TOTP: %w", ErrWrongCode)
	}
	var codes []string
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE users SET totp_secret = ?, totp_last_step = ? WHERE id = ? AND totp_secret IS NULL`,
			parsed.String(), step, s.User.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrTOTPOn)
		}
		if codes, err = replaceRecoveryCodes(ctx, tx, s.User.ID); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "totp_on", "")
	})
	if err != nil {
		return nil, fmt.Errorf("turn on TOTP: %w", err)
	}
	a.limiter.Succeeded(s.User.Username) // only now has every factor passed
	return codes, nil
}

// DisableTOTP turns two-factor login off for s's user, after checking the
// password and a code.
func (a *Accounts) DisableTOTP(ctx context.Context, s Session, password, code string) error {
	if err := a.checkPassword(ctx, s.User, password); err != nil {
		return fmt.Errorf("turn off TOTP: %w", err)
	}
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := a.useCode(ctx, tx, s.User, code); err != nil {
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

// NewRecoveryCodes replaces the recovery codes of s's user, after checking
// the password and a code, and returns the new ones: the only time anyone
// sees them.
func (a *Accounts) NewRecoveryCodes(ctx context.Context, s Session, password, code string) ([]string, error) {
	if err := a.checkPassword(ctx, s.User, password); err != nil {
		return nil, fmt.Errorf("new recovery codes: %w", err)
	}
	var codes []string
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		err := a.useCode(ctx, tx, s.User, code)
		if err != nil {
			return err
		}
		if codes, err = replaceRecoveryCodes(ctx, tx, s.User.ID); err != nil {
			return err
		}
		return audit(ctx, tx, s.Actor(), "recovery_codes_new", "")
	})
	if err != nil {
		return nil, fmt.Errorf("new recovery codes: %w", err)
	}
	a.limiter.Succeeded(s.User.Username)
	return codes, nil
}

// RecoveryCodesLeft counts the recovery codes s's user has not used yet.
func (a *Accounts) RecoveryCodesLeft(ctx context.Context, s Session) (int, error) {
	var n int
	if err := a.db.QueryRowContext(ctx, `SELECT count(*) FROM recovery_codes WHERE user_id = ?`, s.User.ID).Scan(&n); err != nil {
		return 0, fmt.Errorf("recovery codes left: %w", err)
	}
	return n, nil
}

// replaceRecoveryCodes gives user id new recovery codes, which it returns,
// in place of any old ones.
func replaceRecoveryCodes(ctx context.Context, tx *sql.Tx, id int64) ([]string, error) {
	if err := deleteRecoveryCodes(ctx, tx, id); err != nil {
		return nil, err
	}
	var codes []string
	for _, c := range auth.NewRecoveryCodes() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`, id, c.Hash()); err != nil {
			return nil, err
		}
		codes = append(codes, c.String())
	}
	return codes, nil
}

func deleteRecoveryCodes(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, id)
	return err
}

// removeTOTP turns two-factor login off for user id, whose recovery codes
// go with it.
func removeTOTP(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE users SET totp_secret = NULL, totp_last_step = 0 WHERE id = ?`, id); err != nil {
		return err
	}
	return deleteRecoveryCodes(ctx, tx, id)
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

// checkCode checks code and uses it up, if u has two-factor login on; with
// it off, any code will do.
func (a *Accounts) checkCode(ctx context.Context, u User, code string) error {
	err := inTx(ctx, a.db, func(tx *sql.Tx) error { return a.useCode(ctx, tx, u, code) })
	if errors.Is(err, ErrTOTPOff) {
		return nil
	}
	return err
}

// useCode checks code, from u's authenticator app or one of u's recovery
// codes, and uses it up. The transaction holds the write lock from its
// start, so two requests with one code cannot both succeed. A wrong or
// already used code is ErrWrongCode; with two-factor login off, any code is
// ErrTOTPOff.
func (a *Accounts) useCode(ctx context.Context, tx *sql.Tx, u User, code string) error {
	var stored string
	var lastStep int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(totp_secret, ''), totp_last_step FROM users WHERE id = ?`,
		u.ID).Scan(&stored, &lastStep); err != nil {
		return err
	}
	if stored == "" {
		return ErrTOTPOff
	}
	if recovery, ok := auth.ParseRecoveryCode(code); ok {
		return useRecoveryCode(ctx, tx, u, recovery)
	}
	secret, err := auth.ParseTOTPSecret(stored)
	if err != nil {
		return fmt.Errorf("user %d: stored %w", u.ID, err)
	}
	step, ok := auth.VerifyTOTP(secret, code, a.now(), lastStep)
	if !ok {
		return ErrWrongCode
	}
	_, err = tx.ExecContext(ctx, `UPDATE users SET totp_last_step = ? WHERE id = ?`, step, u.ID)
	return err
}

// useRecoveryCode deletes code from u's recovery codes; ErrWrongCode means
// it is not one of them.
func useRecoveryCode(ctx context.Context, tx *sql.Tx, u User, code auth.RecoveryCode) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND code_hash = ?`, u.ID, code.Hash())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, ErrWrongCode)
	}
	return audit(ctx, tx, Actor{UserID: u.ID}, "recovery_code_used", "")
}
