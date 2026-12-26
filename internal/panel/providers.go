package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/oidc"
)

var (
	// ErrProviderNotFound means the panel has no login provider with that id.
	ErrProviderNotFound = errors.New("login provider not found")
	// ErrProviderTaken means there is a login provider with that name, in any
	// case, or at that address.
	ErrProviderTaken = errors.New("there is a login provider with that name or address already")
	// ErrInvalidProvider means that what an admin typed can't be a login
	// provider's.
	ErrInvalidProvider = errors.New("invalid login provider")
)

const maxClientText = 512 // bytes, of a client ID or secret

// LoginProvider is a provider that users can log in with, as an admin sees it.
// Its client secret never leaves the panel.
type LoginProvider struct {
	ID       int64
	Name     string
	Issuer   string // its address
	ClientID string
	// MakesAccounts: whoever has an account there gets one here at the first
	// login.
	MakesAccounts bool
	Links         int // how many users have linked an account there
}

// ProviderSettings is what an admin sets of a login provider.
type ProviderSettings struct {
	Name          string
	ClientID      string
	ClientSecret  string // "" keeps the one that is stored
	MakesAccounts bool
}

// parse returns st without spaces around its texts, or everything wrong with
// it as a ProblemsError.
func (st ProviderSettings) parse() (ProviderSettings, error) {
	var problems []string
	name, ok := displayName(st.Name)
	if !ok {
		problems = append(problems, fmt.Sprintf("The name must have 1 to %d characters.", maxDisplayName))
	}
	st.Name = name
	st.ClientID = strings.TrimSpace(st.ClientID)
	if st.ClientID == "" || !isClientText(st.ClientID) {
		problems = append(problems, "The client ID must be the one that the provider shows.")
	}
	st.ClientSecret = strings.TrimSpace(st.ClientSecret)
	if !isClientText(st.ClientSecret) {
		problems = append(problems, "The client secret must be the one that the provider shows.")
	}
	if len(problems) > 0 {
		return ProviderSettings{}, &ProblemsError{What: ErrInvalidProvider, Problems: problems}
	}
	return st, nil
}

// isClientText reports whether s can be a client ID or secret: printable
// ASCII, as the standard has them.
func isClientText(s string) bool {
	return len(s) <= maxClientText && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' })
}

// String is for the audit log.
func (st ProviderSettings) String() string {
	if st.MakesAccounts {
		return st.Name + ", makes accounts"
	}
	return st.Name
}

// LoginProviders lists the login providers by name. Admins only.
func (a *Accounts) LoginProviders(ctx context.Context, by Actor) ([]LoginProvider, error) {
	if !by.Admin {
		return nil, fmt.Errorf("login providers: %w", ErrForbidden)
	}
	rows, err := a.db.QueryContext(ctx, `SELECT id, name, issuer, client_id, make_accounts,
		(SELECT count(*) FROM oidc_links WHERE provider_id = id) FROM oidc_providers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("login providers: %w", err)
	}
	defer rows.Close()
	var list []LoginProvider
	for rows.Next() {
		var p LoginProvider
		if err := rows.Scan(&p.ID, &p.Name, &p.Issuer, &p.ClientID, &p.MakesAccounts, &p.Links); err != nil {
			return nil, fmt.Errorf("login providers: %w", err)
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("login providers: %w", err)
	}
	return list, nil
}

// NextLoginProvider returns the id that the next new login provider gets. The
// callback address has it, and a provider wants that address before it gives
// the client ID and secret that AddLoginProvider needs. Admins only.
func (a *Accounts) NextLoginProvider(ctx context.Context, by Actor) (int64, error) {
	if !by.Admin {
		return 0, fmt.Errorf("next login provider: %w", ErrForbidden)
	}
	var id int64
	if err := a.db.QueryRowContext(ctx, `SELECT coalesce(max(seq), 0) + 1 FROM sqlite_sequence WHERE name = 'oidc_providers'`).Scan(&id); err != nil {
		return 0, fmt.Errorf("next login provider: %w", err)
	}
	return id, nil
}

// AddLoginProvider adds the provider at address, after asking it who it is, and
// returns its id. An address that can't be a provider's is oidc.ErrAddress,
// and one where none answers oidc.ErrUnavailable. Admins only.
func (a *Accounts) AddLoginProvider(ctx context.Context, by Actor, address string, st ProviderSettings) (int64, error) {
	if !by.Admin {
		return 0, fmt.Errorf("add login provider: %w", ErrForbidden)
	}
	st, err := st.parse()
	if err == nil && st.ClientSecret == "" {
		err = &ProblemsError{What: ErrInvalidProvider, Problems: []string{"The client secret is missing."}}
	}
	if err != nil {
		return 0, fmt.Errorf("add login provider: %w", err)
	}
	issuer, err := a.oidc.Discover(ctx, address)
	if err != nil {
		return 0, fmt.Errorf("add login provider: %w", err)
	}
	var id int64
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := providerFree(ctx, tx, 0, st.Name, issuer); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO oidc_providers (name, issuer, client_id, client_secret, make_accounts)
			VALUES (?, ?, ?, ?, ?) RETURNING id`, st.Name, issuer, st.ClientID, st.ClientSecret, st.MakesAccounts).Scan(&id); err != nil {
			return err
		}
		return audit(ctx, tx, by, "provider_add", st.String()+", "+issuer)
	})
	if err != nil {
		return 0, fmt.Errorf("add login provider: %w", err)
	}
	return id, nil
}

// SetLoginProvider changes login provider id. Its address stays: users are
// known by who they are there, which is someone else elsewhere. Admins only.
func (a *Accounts) SetLoginProvider(ctx context.Context, by Actor, id int64, st ProviderSettings) error {
	if !by.Admin {
		return fmt.Errorf("change login provider %d: %w", id, ErrForbidden)
	}
	st, err := st.parse()
	if err != nil {
		return fmt.Errorf("change login provider %d: %w", id, err)
	}
	err = inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := providerFree(ctx, tx, id, st.Name, ""); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE oidc_providers SET name = ?, client_id = ?,
			client_secret = coalesce(nullif(?, ''), client_secret), make_accounts = ? WHERE id = ?`,
			st.Name, st.ClientID, st.ClientSecret, st.MakesAccounts, id)
		if err := oneRow(res, err, ErrProviderNotFound); err != nil {
			return err
		}
		return audit(ctx, tx, by, "provider_change", st.String())
	})
	if err != nil {
		return fmt.Errorf("change login provider %d: %w", id, err)
	}
	return nil
}

// providerFree returns ErrProviderTaken if a provider other than id has name or
// issuer.
func providerFree(ctx context.Context, tx *sql.Tx, id int64, name, issuer string) error {
	var taken bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM oidc_providers WHERE id != ? AND (name = ? OR issuer = ?))`,
		id, name, issuer).Scan(&taken)
	if err == nil && taken {
		return ErrProviderTaken
	}
	return err
}

// RemoveLoginProvider removes login provider id and every link to it, and ends
// the sessions of the users who had one, since it may have started them; only s
// itself goes on. Admins only.
func (a *Accounts) RemoveLoginProvider(ctx context.Context, s Session, id int64) error {
	by := s.Actor()
	if !by.Admin {
		return fmt.Errorf("remove login provider %d: %w", id, ErrForbidden)
	}
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := exec(ctx, tx, `DELETE FROM sessions WHERE token_hash != ? AND user_id IN
			(SELECT user_id FROM oidc_links WHERE provider_id = ?)`, []byte(s.tokenHash), id); err != nil {
			return err
		}
		var name string // the links go with the provider's row
		err := tx.QueryRowContext(ctx, `DELETE FROM oidc_providers WHERE id = ? RETURNING name`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrProviderNotFound
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, by, "provider_remove", name)
	})
	if err != nil {
		return fmt.Errorf("remove login provider %d: %w", id, err)
	}
	return nil
}

// loginProvider returns login provider id as internal/oidc wants it, and its
// name.
func (a *Accounts) loginProvider(ctx context.Context, id int64) (oidc.Provider, string, error) {
	var p oidc.Provider
	var name string
	err := a.db.QueryRowContext(ctx, `SELECT name, issuer, client_id, client_secret FROM oidc_providers WHERE id = ?`, id).Scan(
		&name, &p.Issuer, &p.ClientID, &p.ClientSecret)
	if errors.Is(err, sql.ErrNoRows) {
		return oidc.Provider{}, "", ErrProviderNotFound
	}
	return p, name, err
}
