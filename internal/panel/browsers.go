package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
)

// AlertBrowser is a browser that shows alerts as notifications.
type AlertBrowser struct {
	ID     int64
	Name   string
	Place  string // the host of the push service
	User   string // who added it
	Paused bool   // User is disabled or no longer an admin, so nothing is sent there
	Last   Delivery
}

// PushKey is what a browser needs to subscribe to alerts: the public half of
// the panel's key, which is made when it is first asked for. Admins only.
func (s *Service) PushKey(ctx context.Context, by Actor) (string, error) {
	if !by.Admin {
		return "", fmt.Errorf("push key: %w", ErrForbidden)
	}
	key, err := s.pushKey(ctx)
	if err != nil {
		return "", err
	}
	return key.Public(), nil
}

// pushKey returns the key that signs notifications. Browsers know its public
// half, so the first one that is stored stays.
func (s *Service) pushKey(ctx context.Context) (alert.PushKey, error) {
	fresh, err := alert.NewPushKey()
	if err != nil {
		return alert.PushKey{}, fmt.Errorf("make the push key: %w", err)
	}
	if err := exec(ctx, s.db, `UPDATE settings SET push_key = ? WHERE push_key IS NULL`, fresh.Bytes()); err != nil {
		return alert.PushKey{}, fmt.Errorf("store the push key: %w", err)
	}
	var raw []byte
	if err := s.db.QueryRowContext(ctx, `SELECT push_key FROM settings`).Scan(&raw); err != nil {
		return alert.PushKey{}, fmt.Errorf("read the push key: %w", err)
	}
	key, err := alert.ParsePushKey(raw)
	if err != nil {
		return alert.PushKey{}, fmt.Errorf("read the push key: %w", err)
	}
	return key, nil
}

// eachBrowser calls do with every browser and how to reach it, in the order
// they were added.
func (s *Service) eachBrowser(ctx context.Context, do func(AlertBrowser, alert.Browser)) error {
	return eachRow(ctx, s.db, `SELECT push_browsers.id, name, username, disabled OR NOT is_admin, endpoint, p256dh, auth
		FROM push_browsers JOIN users ON users.id = user_id ORDER BY push_browsers.id`, func(rows *sql.Rows) error {
		var (
			shown AlertBrowser
			b     alert.Browser
		)
		if err := rows.Scan(&shown.ID, &shown.Name, &shown.User, &shown.Paused, &b.Address, &b.Key, &b.Auth); err != nil {
			return err
		}
		shown.Place, shown.Last = b.String(), s.alerts.last(placeID{browser: true, id: shown.ID})
		do(shown, b)
		return nil
	})
}

// pushBrowsers returns the browsers that are not paused, as recipients.
func (s *Service) pushBrowsers(ctx context.Context) ([]recipient, error) {
	var (
		list     []recipient
		browsers []alert.Browser
	)
	err := s.eachBrowser(ctx, func(shown AlertBrowser, b alert.Browser) {
		if !shown.Paused {
			list = append(list, recipient{id: placeID{browser: true, id: shown.ID}, name: shown.Name, place: shown.Place})
			browsers = append(browsers, b)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("alert browsers: %w", err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	key, err := s.pushKey(ctx)
	if err != nil {
		return nil, err
	}
	for i, b := range browsers {
		list[i].to = b.With(key)
	}
	return list, nil
}

// AlertBrowsers lists the browsers that show alerts, of every admin, in the
// order they were added. Admins only.
func (s *Service) AlertBrowsers(ctx context.Context, by Actor) ([]AlertBrowser, error) {
	if !by.Admin {
		return nil, fmt.Errorf("alert browsers: %w", ErrForbidden)
	}
	var list []AlertBrowser
	if err := s.eachBrowser(ctx, func(shown AlertBrowser, _ alert.Browser) { list = append(list, shown) }); err != nil {
		return nil, fmt.Errorf("alert browsers: %w", err)
	}
	return list, nil
}

// AddAlertBrowser has b, which the page calls name, show every alert as long as
// by is an admin. A browser that is there already becomes by's. Admins only,
// and not the CLI: it is no user.
func (s *Service) AddAlertBrowser(ctx context.Context, by Actor, name string, b alert.Browser) error {
	if !by.Admin || by.UserID == 0 {
		return fmt.Errorf("add an alert browser: %w", ErrForbidden)
	}
	name, ok := displayName(name)
	if !ok {
		return fmt.Errorf("add an alert browser: %w", ErrAlertName)
	}
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := exec(ctx, tx, `INSERT INTO push_browsers (user_id, name, endpoint, p256dh, auth, created_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (endpoint) DO UPDATE SET user_id = excluded.user_id, name = excluded.name, p256dh = excluded.p256dh, auth = excluded.auth`,
			by.UserID, name, b.Address, b.Key, b.Auth, s.now().UTC().Format(timeFormat)); err != nil {
			return err
		}
		return audit(ctx, tx, by, "alert_browser_add", fmt.Sprintf("%s, %s", name, b))
	})
	if err != nil {
		return fmt.Errorf("add an alert browser: %w", err)
	}
	return nil
}

// RemoveAlertBrowser has browser id show no more alerts. Admins only.
func (s *Service) RemoveAlertBrowser(ctx context.Context, by Actor, id int64) error {
	return s.removePlace(ctx, by, `DELETE FROM push_browsers WHERE id = ? RETURNING name`, id, "alert_browser_remove")
}

// TestAlertBrowser is TestAlertTarget for browser id. One that is paused gets
// no test either.
func (s *Service) TestAlertBrowser(ctx context.Context, by Actor, id int64) error {
	return s.testAlert(ctx, by, placeID{browser: true, id: id})
}

// removePlace deletes the row id with query, which returns its name, and logs
// that as action.
func (s *Service) removePlace(ctx context.Context, by Actor, query string, id int64, action string) error {
	if !by.Admin {
		return fmt.Errorf("remove alerts: %w", ErrForbidden)
	}
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx, query, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoAlertTarget
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, by, action, name)
	})
	if err != nil {
		return fmt.Errorf("remove alerts: %w", err)
	}
	return nil
}
