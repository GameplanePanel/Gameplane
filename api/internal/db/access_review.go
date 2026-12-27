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
			return fmt.Errorf("check scope assignment reviewer: %w", err)
		}
		if ok {
			return nil
		}
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_reset_review
		WHERE disposition='pending' AND source IN ('collaborator','supplemental') AND subject_id=? AND cluster=?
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
		AND NOT EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)
		AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*'`, id).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("verify primary administrator: %w", err)
	}
	return n == 1, nil
}

// CheckReplacement binds an explicit review decision to the original subject
// and immutable target. A replacement UID needs its own new assignment.
func CheckReplacement(ctx context.Context, tx *sql.Tx, id string, actor, subject int64, kind, registration, namespace, server string) error {
	if id == "" {
		return nil
	}
	ok, err := IsPrimaryPanelAdmin(ctx, tx, actor)
	if err != nil {
		return fmt.Errorf("check replacement reviewer: %w", err)
	}
	if !ok {
		return ErrPendingAccessReview
	}
	var n int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_reset_review WHERE id=? AND disposition='pending' AND subject_id=?
		AND source=? AND registration_uid=? AND namespace_uid=? AND server_uid=? AND registration_uid<>'' AND (namespace='*' OR namespace_uid<>'')`, id, subject, kind, registration, namespace, server).Scan(&n)
	if err != nil {
		return fmt.Errorf("verify pending replacement: %w", err)
	}
	if n != 1 {
		return ErrAccessConflict
	}
	return nil
}

// ResolveReview records one explicit decision in the same transaction as any
// replacement grant. Concurrent editors cannot resolve a row twice.
func ResolveReview(ctx context.Context, tx *sql.Tx, id string, actor int64, decision string) error {
	if id == "" {
		return nil
	}
	ok, err := IsPrimaryPanelAdmin(ctx, tx, actor)
	if err != nil {
		return fmt.Errorf("check decision maker: %w", err)
	}
	if !ok {
		return ErrPendingAccessReview
	}
	if decision != "assigned" && decision != "keep-removed" {
		return ErrAccessChange
	}
	result, err := tx.ExecContext(ctx, `UPDATE access_reset_review SET disposition=?,decided_by=?,decided_at=? WHERE id=? AND disposition='pending'`, decision, actor, NowTimestamp(), id)
	if err != nil {
		return fmt.Errorf("record access review decision: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check access review update count: %w", err)
	}
	if n != 1 {
		return ErrAccessConflict
	}
	return nil
}
