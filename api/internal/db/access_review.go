package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrPendingAccessReview identifies a replacement that requires the primary
// panel admin. Respond with an ordinary authorization denial to a delegate.
var ErrPendingAccessReview = errors.New("assignment requires primary administrator review")

// CheckScopeAssignmentGuards applies the reset review boundary to all scoped
// assignment editors. A whole-cluster replacement can cover an outstanding
// namespace or direct assignment and must observe the same review hold.
// The caller separately checks transferable rights and applicable Blocks.
func CheckScopeAssignmentGuards(ctx context.Context, tx *sql.Tx, actorID, subjectID int64,
	cluster, namespace, registrationUID, namespaceUID string, primaryAdmin bool) error {
	if cluster == "" || registrationUID == "" || namespace == "" || (namespace == "*") != (namespaceUID == "") {
		return fmt.Errorf("assignment requires a verified scope")
	}
	if primaryAdmin {
		// Re-read the protected predicate in the transaction that mutates the
		// assignment. The caller's preview may predate a demotion.
		ok, err := IsPrimaryPanelAdmin(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_reset_review
		WHERE disposition='pending' AND subject_id=? AND cluster=?
		AND (namespace='*' OR ?='*' OR namespace=?)`, subjectID, cluster, namespace, namespace).Scan(&pending); err != nil {
		return fmt.Errorf("check pending scope review: %w", err)
	}
	if pending != 0 {
		return ErrPendingAccessReview
	}
	return nil
}

// IsPrimaryPanelAdmin verifies the authoritative account, protected role and
// logical binding in the caller's policy snapshot.
func IsPrimaryPanelAdmin(ctx context.Context, q Reader, id int64) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users u
		JOIN user_role_bindings b ON u.id=b.user_id AND u.role=b.role_name
		JOIN roles r ON u.role=r.name JOIN role_permissions p ON p.role_name=r.name
		WHERE u.id=? AND u.suspended=0 AND u.role='admin' AND r.builtin=1 AND p.permission='*'
		AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*'`, id).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("verify primary administrator: %w", err)
	}
	return n == 1, nil
}
