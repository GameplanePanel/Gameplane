package db

import (
	"errors"
	"testing"
)

func TestPendingAdminCannotReviewOrReplaceAssignments(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	reviewer := insertUser(t, s, "reviewer", "admin")
	other := insertUser(t, s, "other", "admin")
	if err := s.SetClusterRoleBinding(ctx, nil, reviewer, "local", "admin"); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsPrimaryPanelAdmin(ctx, s.DB, reviewer); err != nil || !ok {
		t.Fatalf("missing primary authority before setup: %v", err)
	}
	tx, err := s.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,primary_role,targets)
		VALUES (?,?,'','','','',0,'admin','[]')`, reviewer, other); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsPrimaryPanelAdmin(ctx, tx, reviewer); err != nil || ok {
		t.Fatalf("pending setup conveyed recovery authority: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO access_reset_review
		(id,subject_id,source,cluster,registration_uid,namespace,namespace_uid,server_uid)
		VALUES ('r',?,'collaborator','local','reg','game','ns','server')`, other); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		CheckScopeAssignmentGuards(ctx, tx, reviewer, other, "local", "game", "reg", "ns", true),
		CheckReplacement(ctx, tx, "r", reviewer, other, "collaborator", "reg", "ns", "server"),
		ResolveReview(ctx, tx, "r", reviewer, "keep-removed"),
	} {
		if !errors.Is(err, ErrPendingAccessReview) {
			t.Fatalf("pending administrator changed assignment review: %v", err)
		}
	}
	var state string
	if err := tx.QueryRowContext(ctx, "SELECT disposition FROM access_reset_review WHERE id='r'").Scan(&state); err != nil || state != "pending" {
		t.Fatalf("unreviewed assignment changed to %q: %v", state, err)
	}
}
