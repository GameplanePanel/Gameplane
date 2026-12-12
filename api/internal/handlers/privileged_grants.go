package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// privilegedPermissions lead to full administrator access: managing users,
// roles and global settings (which include sign-in providers), minting
// cluster credentials, and the "*" wildcard itself. Only a full
// administrator may grant them, assign a role that carries them, or change
// an account that holds them, so a delegated manager can never raise
// anyone, themselves included, to administrator.
var privilegedPermissions = []string{"*", "users:manage", "roles:manage", "config:manage", "cluster:manage"}

// isPrivilegedPermission reports whether perm is one of privilegedPermissions.
func isPrivilegedPermission(perm string) bool {
	for _, p := range privilegedPermissions {
		if p == perm {
			return true
		}
	}
	return false
}

// isFullAdmin reports whether u holds the "*" wildcard (the built-in admin role).
func isFullAdmin(u *auth.User) bool {
	return u.IsPrimaryAdmin()
}

// roleIsPrivileged reports whether role grants a privileged permission.
func roleIsPrivileged(ctx context.Context, q db.Reader, role string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM role_permissions
		 WHERE role_name = ? AND permission IN ('*', 'users:manage', 'roles:manage', 'config:manage', 'cluster:manage')`,
		role).Scan(&n); err != nil {
		return false, fmt.Errorf("check privileged role %q: %w", role, err)
	}
	return n > 0, nil
}

// SELECTs using this predicate alias the target users row as u.
const privilegedPrimaryRole = `EXISTS (
	SELECT 1 FROM user_role_bindings b JOIN role_permissions rp ON rp.role_name = b.role_name
	WHERE b.user_id = u.id AND b.role_name = u.role AND b.binding_kind='primary'
	  AND b.cluster='local' AND b.namespace='*'
	  AND rp.permission IN ('*', 'users:manage', 'roles:manage', 'config:manage', 'cluster:manage')
)`

func userIsPrivileged(ctx context.Context, q db.Reader, userID int64) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users u WHERE u.id=? AND `+privilegedPrimaryRole,
		userID).Scan(&n); err != nil {
		return false, fmt.Errorf("check privileged user %d: %w", userID, err)
	}
	return n > 0, nil
}

// allowRoleGrant answers 403 and returns false when a caller who is not a
// full administrator tries to give someone a privileged role.
func allowRoleGrant(w http.ResponseWriter, req *http.Request, q db.Reader, role string) bool {
	if isFullAdmin(auth.UserFromContext(req.Context())) {
		return true
	}
	privileged, err := roleIsPrivileged(req.Context(), q, role)
	if err != nil {
		httperr.Write(w, req, err)
		return false
	}
	if privileged {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return false
	}
	return true
}

// allowTargetChange applies the primary role and workload ceiling to account mutations.
func allowTargetChange(w http.ResponseWriter, req *http.Request, q db.Reader, targetID int64) bool {
	return allowTargetChangeAs(w, req, q, targetID, auth.UserFromContext(req.Context()))
}

func allowTargetChangeAs(w http.ResponseWriter, req *http.Request, q db.Reader, targetID int64, u *auth.User) bool {
	allowed, err := accountTargetEditable(req.Context(), q, targetID, u)
	if err != nil {
		httperr.Write(w, req, err)
		return false
	}
	if !allowed {
		return accountDenied(w, req)
	}
	return true
}

func accountTargetEditable(ctx context.Context, q db.Reader, targetID int64, actor *auth.User) (bool, error) {
	if actor == nil {
		return false, nil
	}
	if actor.ID == targetID || actor.IsPrimaryAdmin() {
		return true, nil
	}
	var role string
	err := q.QueryRowContext(ctx, "SELECT role FROM users WHERE id=?", targetID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		// Leave missing-account handling to the caller's own lookup.
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read target account role: %w", err)
	}
	if allowed, err := panelRoleConveyable(ctx, q, role, actor); err != nil || !allowed {
		return false, err
	}
	return accountWithoutWorkloadAccess(ctx, q, targetID, access.Target{})
}
