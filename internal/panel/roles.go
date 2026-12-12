package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrInvalidRole means a role is not viewer, operator or owner.
var ErrInvalidRole = errors.New("invalid role: use viewer, operator or owner")

// Role is what a user may do on one server; see the permissions table in
// docs/design.md. Admins may do everything on every server without one.
type Role string

// The roles, weakest first.
const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
	RoleOwner    Role = "owner"
)

// rank orders the roles; none, or an unknown one, ranks 0.
var rank = map[Role]int{RoleViewer: 1, RoleOperator: 2, RoleOwner: 3}

// Can reports whether by may do what needs at least role min on a server
// where they hold role ("" for none). Admins may do everything.
func Can(by Actor, role, min Role) bool {
	return by.Admin || (rank[min] > 0 && rank[role] >= rank[min])
}

// allow is Can as an error. A user with no role gets ErrNotFound, as for a
// server that does not exist, so that other servers' existence does not
// leak; a weaker role gets ErrForbidden.
func allow(by Actor, role, min Role) error {
	switch {
	case Can(by, role, min):
		return nil
	case role == "":
		return ErrNotFound
	}
	return ErrForbidden
}

// ParseRole returns the role named s.
func ParseRole(s string) (Role, error) {
	switch r := Role(s); r {
	case RoleViewer, RoleOperator, RoleOwner:
		return r, nil
	}
	return "", fmt.Errorf("role %q: %w", s, ErrInvalidRole)
}

// Grant is a user's role on a server.
type Grant struct {
	Username string
	Role     Role
}

// Roles lists who has which role on server id, by username. Owners and
// admins only.
func (a *Accounts) Roles(ctx context.Context, by Actor, serverID int64) ([]Grant, error) {
	var list []Grant
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if err := canManage(ctx, tx, by, serverID); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT username, role FROM server_roles JOIN users ON users.id = user_id
			WHERE server_id = ? ORDER BY username`, serverID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g Grant
			if err := rows.Scan(&g.Username, &g.Role); err != nil {
				return err
			}
			list = append(list, g)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("roles on server %d: %w", serverID, err)
	}
	return list, nil
}

// GrantRole gives user username role on server id, replacing any role
// they had. Admins may grant any role; owners may grant viewer and
// operator, and may not change an owner's role, their own included.
func (a *Accounts) GrantRole(ctx context.Context, by Actor, serverID int64, username string, role Role) error {
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		if _, err := ParseRole(string(role)); err != nil {
			return err
		}
		t, err := roleTargetOf(ctx, tx, by, serverID, username)
		if err != nil {
			return err
		}
		if t.ownerOnly && (role == RoleOwner || t.current == RoleOwner) {
			return ErrForbidden
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO server_roles (user_id, server_id, role) VALUES (?, ?, ?)
			ON CONFLICT (user_id, server_id) DO UPDATE SET role = excluded.role`, t.userID, serverID, role); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, serverID, "role_grant", t.username+" "+string(role))
	})
	if err != nil {
		return fmt.Errorf("grant %s on server %d to %s: %w", role, serverID, username, err)
	}
	return nil
}

// RevokeRole takes user username's role on server id away; revoking from a
// user with no role does nothing. Admins may revoke any role; owners may
// revoke viewer and operator.
func (a *Accounts) RevokeRole(ctx context.Context, by Actor, serverID int64, username string) error {
	err := inTx(ctx, a.db, func(tx *sql.Tx) error {
		t, err := roleTargetOf(ctx, tx, by, serverID, username)
		if err != nil || t.current == "" {
			return err
		}
		if t.ownerOnly && t.current == RoleOwner {
			return ErrForbidden
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_roles WHERE user_id = ? AND server_id = ?`, t.userID, serverID); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, serverID, "role_revoke", t.username)
	})
	if err != nil {
		return fmt.Errorf("revoke role on server %d from %s: %w", serverID, username, err)
	}
	return nil
}

// roleTarget is a role change about to be made.
type roleTarget struct {
	ownerOnly bool // the actor is an owner, not an admin
	userID    int64
	username  string
	current   Role // "" for none
}

// roleTargetOf checks that by may manage roles on server id and finds the
// user called username and their current role there.
func roleTargetOf(ctx context.Context, tx *sql.Tx, by Actor, serverID int64, username string) (roleTarget, error) {
	if err := canManage(ctx, tx, by, serverID); err != nil {
		return roleTarget{}, err
	}
	t := roleTarget{ownerOnly: !by.Admin} // canManage let a non-admin through: an owner
	name, _ := canonicalUsername(username)
	err := tx.QueryRowContext(ctx, `SELECT id, username, coalesce((SELECT role FROM server_roles WHERE user_id = users.id AND server_id = ?), '')
		FROM users WHERE username = ?`, serverID, name).Scan(&t.userID, &t.username, &t.current)
	if errors.Is(err, sql.ErrNoRows) {
		return roleTarget{}, ErrUserNotFound
	}
	return t, err
}

// canManage checks that by may manage roles on server id: an admin or an
// owner (see allow).
func canManage(ctx context.Context, tx *sql.Tx, by Actor, serverID int64) error {
	var exists bool
	var role Role
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM servers WHERE id = ?1),
		coalesce((SELECT role FROM server_roles WHERE user_id = ?2 AND server_id = ?1), '')`,
		serverID, by.UserID).Scan(&exists, &role); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return allow(by, role, RoleOwner)
}
