package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Execer is satisfied by *sql.DB and *sql.Tx, so role-binding writes can
// run either standalone or inside a caller's transaction.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// SetClusterRoleBinding updates only the protected logical primary binding.
// A workload binding may independently name the same user, role and local/*.
func (s *Store) SetClusterRoleBinding(ctx context.Context, ex Execer, userID int64, cluster, role string) error {
	if ex == nil {
		ex = s.DB
	}
	if cluster != "local" {
		return fmt.Errorf("primary panel role requires logical local scope")
	}
	res, err := ex.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind)
		SELECT ?, r.name, 'local', '*', 'primary' FROM roles r WHERE r.name=?
		AND NOT EXISTS (SELECT 1 FROM workload_role_scopes s WHERE s.role_name=r.name)
		ON CONFLICT (user_id) WHERE binding_kind='primary' DO UPDATE SET role_name=excluded.role_name`, userID, role)
	if err != nil {
		return fmt.Errorf("set cluster role binding: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count primary panel bindings updated: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("role %q is unavailable for primary assignment", role)
	}
	return nil
}

// DeleteUserBindings removes every role binding for a user. modernc
// sqlite runs with foreign_keys OFF, so ON DELETE CASCADE doesn't fire —
// callers must clean up bindings explicitly on user delete.
func (s *Store) DeleteUserBindings(ctx context.Context, ex Execer, userID int64) error {
	if ex == nil {
		ex = s.DB
	}
	if _, err := ex.ExecContext(ctx, `DELETE FROM user_role_bindings WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete user bindings: %w", err)
	}
	return nil
}

// Reader is the common read interface of a pool and a transaction.
type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Roles reads authorization state from the caller's chosen transaction or pool.
type Roles struct{ Reader }

// RoleExists reports whether a role with the given name exists.
func (s *Store) RoleExists(ctx context.Context, name string) (bool, error) {
	return (Roles{s.DB}).RoleExists(ctx, name)
}

// RoleExists reports whether the named role exists in this snapshot.
func (r Roles) RoleExists(ctx context.Context, name string) (bool, error) {
	var x int
	err := r.QueryRowContext(ctx, `SELECT 1 FROM roles WHERE name = ?`, name).Scan(&x)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("role exists: %w", err)
	}
	return true, nil
}

// Match LoadPrimaryPerms: only the real built-in admin role has a wildcard.
const managerPermission = "(rp.permission='users:manage' OR (rp.permission='*' AND r.name='admin' AND r.builtin=1))"

// RoleGrantsUserManagement reports whether the role grants user management.
func (s *Store) RoleGrantsUserManagement(ctx context.Context, role string) (bool, error) {
	return (Roles{s.DB}).RoleGrantsUserManagement(ctx, role)
}

// RoleGrantsUserManagement checks the role's user-management permission.
func (r Roles) RoleGrantsUserManagement(ctx context.Context, role string) (bool, error) {
	var n int
	err := r.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM role_permissions rp JOIN roles r ON r.name=rp.role_name
		 WHERE rp.role_name = ? AND `+managerPermission,
		role).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("role grants user management: %w", err)
	}
	return n > 0, nil
}

// UserManagesUsers checks the enabled user's primary role.
func (s *Store) UserManagesUsers(ctx context.Context, userID int64) (bool, error) {
	return (Roles{s.DB}).UserManagesUsers(ctx, userID)
}

// UserManagesUsers checks the user's current primary role.
func (r Roles) UserManagesUsers(ctx context.Context, userID int64) (bool, error) {
	var n int
	err := r.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM users u
		JOIN roles r ON r.name = u.role
		JOIN role_permissions rp ON rp.role_name = r.name
		WHERE u.id = ? AND u.suspended = 0 AND `+managerPermission, userID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("user manages users: %w", err)
	}
	return n > 0, nil
}

// UserManagerCount counts users whose primary (cluster-wide) role can
// manage users. Used to refuse demoting/deleting the last such user so
// the cluster never loses all user administration.
func (s *Store) UserManagerCount(ctx context.Context) (int, error) {
	return (Roles{s.DB}).UserManagerCount(ctx)
}

// UserManagerCount counts the users with user-management permission.
func (r Roles) UserManagerCount(ctx context.Context) (int, error) {
	var n int
	err := r.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT u.id)
		FROM users u
		JOIN roles r ON r.name = u.role
		JOIN role_permissions rp ON rp.role_name = r.name
		WHERE u.suspended = 0 AND `+managerPermission).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count user managers: %w", err)
	}
	return n, nil
}

// UserManagerCountExcludingRole counts users whose primary (cluster-wide)
// role can manage users, leaving out users whose primary role is role.
// A role edit that removes users:manage uses it to check that some other
// user can still manage users afterwards.
func (s *Store) UserManagerCountExcludingRole(ctx context.Context, role string) (int, error) {
	return (Roles{s.DB}).UserManagerCountExcludingRole(ctx, role)
}

// UserManagerCountExcludingRole counts the managers whose primary role differs.
func (r Roles) UserManagerCountExcludingRole(ctx context.Context, role string) (int, error) {
	var n int
	err := r.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT u.id)
		FROM users u
		JOIN roles r ON r.name = u.role
		JOIN role_permissions rp ON rp.role_name = r.name
		WHERE u.suspended = 0 AND `+managerPermission+` AND u.role <> ?`, role).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count user managers outside role: %w", err)
	}
	return n, nil
}

// Role sources (spec 034): where a user's role came from.
const (
	RoleSourceSSO        = "sso"         // sign-in applies the SSO rule result
	RoleSourceSSOPending = "sso_pending" // returned to SSO control; next sign-in applies the rules
	RoleSourceManual     = "manual"      // set by hand; sign-in never changes it
)

// ValidRoleSource reports whether s is one of the three role sources.
func ValidRoleSource(s string) bool {
	switch s {
	case RoleSourceSSO, RoleSourceSSOPending, RoleSourceManual:
		return true
	}
	return false
}

// RoleSource returns the user's stored role source.
func (s *Store) RoleSource(ctx context.Context, userID int64) (string, error) {
	var src string
	if err := s.DB.QueryRowContext(ctx, `SELECT role_source FROM users WHERE id = ?`, userID).Scan(&src); err != nil {
		return "", fmt.Errorf("read role source: %w", err)
	}
	return src, nil
}

// SetRoleSource stores the user's role source. Pass ex to run inside a
// transaction, or nil to use the store's connection.
func (s *Store) SetRoleSource(ctx context.Context, ex Execer, userID int64, source string) error {
	if !ValidRoleSource(source) {
		return fmt.Errorf("set role source: invalid value %q", source)
	}
	if ex == nil {
		ex = s.DB
	}
	if _, err := ex.ExecContext(ctx, `UPDATE users SET role_source = ? WHERE id = ?`, source, userID); err != nil {
		return fmt.Errorf("set role source: %w", err)
	}
	return nil
}
