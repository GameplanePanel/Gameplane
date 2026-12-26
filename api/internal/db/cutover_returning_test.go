package db_test

import (
	"errors"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func rehearseReturningInventory(t *testing.T, store *db.Store) {
	t.Helper()
	ctx := t.Context()
	marker := func(cluster string) string {
		t.Helper()
		var id string
		if err := store.DB.QueryRowContext(ctx, "SELECT id FROM access_reset_review WHERE source='inventory' AND cluster=?", cluster).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	local, remote := marker("local"), marker("remote")
	inspect := func(id string, live ...reset.Scope) reset.ReturningReview {
		t.Helper()
		out, err := reset.InspectReturning(ctx, store.DB, id, live)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	original := reset.Scope{Cluster: "local", Registration: "cluster1", Namespace: "games", NamespaceUID: "ns1",
		Servers: []reset.Server{{Name: "survival", UID: "server1", Collaborators: []string{"2", "3", "3", "missing"}}}}
	checkScope := func(result reset.ReturningReview, status string, n int) {
		t.Helper()
		if len(result.Scopes) != 1 || result.Scopes[0].Status != status || len(result.Items) != n {
			t.Fatalf("expected scope %s and %d observations, got %+v", status, n, result)
		}
	}
	checkScope(inspect(local), "unavailable", 0)
	replacement := original
	replacement.Registration = "same-name-re-registration"
	checkScope(inspect(local, replacement), "registration-changed", 0)
	replacement.Registration, replacement.NamespaceUID = original.Registration, "same-name-namespace"
	checkScope(inspect(local, replacement), "namespace-changed", 0)
	again := inspect(local, original)
	checkScope(again, "namespace-matched", 1)
	if again.Items[0].Unverified != "relationship-unverified" || again.Items[0].Subject != 3 {
		t.Fatalf("reopened the decided collaborator or trusted a later annotation: %+v", again)
	}
	replacement = original
	replacement.Servers = []reset.Server{{Name: "survival", UID: "new-server", Collaborators: []string{"2"}}, {Name: "new", UID: "never-seen", Collaborators: []string{"missing"}}}
	returned := inspect(local, replacement)
	checkScope(returned, "namespace-matched", 2)
	for _, it := range returned.Items {
		if it.UID == "new-server" && it.Unverified != "server-changed" || it.UID == "never-seen" && (it.Unverified != "former-server-unknown" || it.Invalid != "missing") {
			t.Fatalf("unexpected historical match: %+v", it)
		}
	}
	partial := reset.Scope{Cluster: "remote", Registration: "reg2", Namespace: "games", NamespaceUID: "current-ns", Unknown: true,
		Servers: []reset.Server{{Name: "survival", UID: "new-server", Collaborators: []string{"2", "2"}}}}
	result := inspect(remote, partial)
	checkScope(result, "former-namespace-unknown", 1)
	if !result.Scopes[0].Partial || result.Items[0].Unverified != "former-namespace-unknown" || result.Items[0].Origin != remote {
		t.Fatalf("incomplete returning inventory presented as verified: %+v", result)
	}
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := reset.EnqueueReturning(ctx, tx, result); err != nil {
		t.Fatal(err)
	}
	item := result.Items[0]
	if err := db.CheckReplacement(ctx, tx, item.ID, 1, 2, "collaborator", partial.Registration, partial.NamespaceUID, item.UID); !errors.Is(err, db.ErrAccessConflict) {
		t.Fatalf("returning observation used as proof of a historical grant: %v", err)
	}
	if err := db.ResolveReview(ctx, tx, item.ID, 1, "keep-removed"); err != nil {
		t.Fatal(err)
	}
	if err := reset.EnqueueReturning(ctx, tx, result); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	checkScope(inspect(remote, partial), "former-namespace-unknown", 0)
	var disposition string
	if err := store.DB.QueryRowContext(ctx, "SELECT disposition FROM access_reset_review WHERE id=?", item.ID).Scan(&disposition); err != nil || disposition != "keep-removed" {
		t.Fatalf("retry changed prior disposition: %q, %v", disposition, err)
	}
	tx, err = store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := db.ResolveReview(ctx, tx, remote, 1, "keep-removed"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := reset.InspectReturning(ctx, store.DB, remote, []reset.Scope{partial}); !errors.Is(err, db.ErrAccessConflict) {
		t.Fatalf("decided inventory marker reopened: %v", err)
	}
}
