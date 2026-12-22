package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrNotConfirmed means a deletion that does not name the server it deletes.
var ErrNotConfirmed = errors.New("type the server's name to delete it")

// Delete removes server id for good, once confirm is its name: its world,
// directory and backups, then every row about it. Only its hours of use are
// kept, in deleted_usage, and the audit row of the deletion. The server must
// be stopped, crashed or sleeping. Admins only. After a failure the server is
// still listed, and deleting it again removes the rest.
func (s *Service) Delete(ctx context.Context, by Actor, id int64, confirm string) error {
	err := s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		switch {
		case !by.Admin:
			return ErrForbidden
		case confirm != srv.Name:
			return ErrNotConfirmed
		case srv.State.Active():
			return ErrNotStopped
		}
		// Servers from before M5 may have directories inside each other's.
		// While srv has its row, no new one can take a place in its own.
		if err := inTx(ctx, s.db, func(tx *sql.Tx) error {
			return claim{id: id, dir: srv.Dir}.free(ctx, tx)
		}); err != nil {
			return err
		}
		// From here on a browser that goes away changes nothing.
		ctx := context.WithoutCancel(ctx)
		if err := s.node.DeleteServer(ctx, srv.spec()); err != nil {
			return err
		}
		now := s.now().UTC().Format(timeFormat)
		return inTx(ctx, s.db, func(tx *sql.Tx) error { return forget(ctx, tx, by, srv, now) })
	})
	if err != nil {
		return fmt.Errorf("delete server %d: %w", id, err)
	}
	return nil
}

// forget deletes every row about srv, after copying its usage to
// deleted_usage with its name and its owners. A run whose end is not
// recorded yet ends now.
func forget(ctx context.Context, tx *sql.Tx, by Actor, srv Server, now string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO deleted_usage (server_id, server_name, owners, started_at, stopped_at, mem_limit_mb)
		SELECT server_id, ?, (SELECT coalesce(group_concat(username, ',' ORDER BY username), '')
			FROM server_roles JOIN users ON users.id = user_id WHERE server_id = ? AND role = ?),
			started_at, coalesce(stopped_at, ?), mem_limit_mb
		FROM usage WHERE server_id = ?`, srv.Name, srv.ID, RoleOwner, now, srv.ID); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM usage WHERE server_id = ?`,
		`DELETE FROM audit_log WHERE server_id = ?`,
		`DELETE FROM servers WHERE id = ?`, // and its roles, by cascade
	} {
		if _, err := tx.ExecContext(ctx, q, srv.ID); err != nil {
			return err
		}
	}
	return audit(ctx, tx, by, "server_delete", fmt.Sprintf("%d %s", srv.ID, srv.Name))
}
