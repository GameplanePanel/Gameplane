package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestScopeReceiptExpiresAndBindsActorAndProposal(t *testing.T) {
	scopeReceiptLifecycle(t, newTestStore(t))
}

func scopeReceiptLifecycle(t *testing.T, store *db.Store) {
	t.Helper()
	ctx := t.Context()
	admin := bindingTestAdmin(t, store)
	other := seedUser(t, store, "different-reviewer", "viewer", "")
	inventory := scopeInventory{namespaces: map[string]string{"games": "a"}}
	impact := scopeImpact{reviewed: []scopeReviewedServer{{Cluster: "west", Namespace: "games", Name: "world", UID: "one"}}}
	review := func(ctx context.Context, actor int64, proposal, token string, preview bool) (string, error) {
		t.Helper()
		tx, err := store.BeginUserManagement(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		out, err := scopeReview(ctx, tx, actor, proposal, inventory, impact, preview, token)
		if err == nil && !preview {
			err = tx.Commit()
		}
		return out, err
	}
	token, err := review(ctx, admin, "assign", "", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []struct {
		actor    int64
		proposal string
	}{{other, "assign"}, {admin, "revoke"}} {
		if _, err = review(ctx, attempt.actor, attempt.proposal, token, false); !errors.Is(err, errScopeChanged) {
			t.Fatalf("incorrect actor or proposal: %v", err)
		}
	}
	if _, err = store.DB.ExecContext(ctx, "UPDATE workload_preview_receipts SET expires_at=0 WHERE token=?", token); err != nil {
		t.Fatal(err)
	}
	if _, err = review(ctx, admin, "assign", token, false); !errors.Is(err, errScopeChanged) {
		t.Fatal("expired receipt accepted")
	}
	for i := range 34 {
		token, err = review(ctx, admin, fmt.Sprint(i), "", true)
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err = store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM workload_preview_receipts WHERE actor_id=?", admin).Scan(&count); err != nil || count != 32 {
		t.Fatalf("retained receipts=%d: %v", count, err)
	}
	if _, err = review(ctx, admin, "33", token, false); err != nil {
		t.Fatal(err)
	}
	if _, err = review(ctx, admin, "33", token, false); !errors.Is(err, errScopeChanged) {
		t.Fatal("consumed receipt accepted")
	}
	if err = store.DB.QueryRowContext(ctx, "SELECT 1 FROM workload_preview_receipts WHERE expires_at=0").Scan(&count); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expired receipt not purged")
	}
}

func TestScopeCountsExcludeUnverifiedAndUnauthorizedTargets(t *testing.T) {
	role := &workloadRole{ServerRoles: []inheritedRole{{ID: "referee", Template: "verified-cs2"}, {ID: "observer"}}}
	rows := []scopeCoverage{
		{UID: "one", Template: "verified-cs2", Installation: "cs2", AfterRoles: []string{"observer", "referee"}},
		{UID: "two", Template: "verified-cs2", Installation: "regional-cs2", AfterRoles: []string{"observer", "referee"}},
		{UID: "three", Template: "", AfterRoles: []string{"observer"}},
	}
	counts := summarizeScope(false, rows, nil, role)
	if counts.After.Matches.Count == nil || *counts.After.Matches.Count != 3 || counts.After.Matches.State != "exact" {
		t.Fatalf("neutral role must cover all three: %+v", counts)
	}
	ref := counts.After.Roles[0]
	if ref.Matches.Count == nil || *ref.Matches.Count != 2 || ref.Matches.State != "partial" || len(ref.Templates) != 1 || len(ref.Templates[0].Installations) != 2 {
		t.Fatalf("unknown effective game and verified aliases: %+v", ref)
	}
	redacted := summarizeScope(true, rows[:1], nil, role)
	if redacted.Servers.State != "partial" || *redacted.Servers.Count != 1 || len(redacted.After.Templates) != 1 || len(redacted.After.Templates[0].Installations) != 1 {
		t.Fatalf("expected authorized lower bounds: %+v", redacted)
	}
	empty := summarizeScope(true, nil, nil, role)
	if empty.Servers.State != "unknown" || empty.Servers.Count != nil || empty.Before.Matches.Count == nil || *empty.Before.Matches.Count != 0 || empty.After.Matches.Count != nil {
		t.Fatalf("zero inheritance vs unknown population: %+v", empty)
	}
}
