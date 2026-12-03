package handlers

import (
	"errors"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestPanelSelectionCeilingAndReplacement(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	seedRole(t, store, "selected-help", "roles:manage", "templates:use")
	id := seedUser(t, store, "selector", "selected-help", "")
	pgBind(t, store, id, "selected-help")
	seedRole(t, store, "build", "templates:use")
	for _, role := range []string{"selected-help", "build"} {
		if _, err := store.DB.ExecContext(ctx, "INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES (?,?,?)", role, "templates:use", "allowed-uid"); err != nil {
			t.Fatal(err)
		}
	}
	actor := &auth.User{ID: id}
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	proposed := []string{"templates:use"}
	live := panelOptions{Options: map[string][]fleetTargetOption{"templates:use": {{ID: "allowed-uid"}, {ID: "superior-uid"}}}}
	unchanged, err := preparePanelSelections(ctx, tx, actor, "build", proposed, nil, live)
	if err != nil || !slices.Equal(unchanged["templates:use"], []string{"allowed-uid"}) {
		t.Fatalf("old-client retention = %v,%v", unchanged, err)
	}
	for _, tc := range []struct {
		name string
		ids  []string
		want error
	}{
		{"empty", nil, errScopeEligibility}, {"unavailable", []string{"replaced-uid"}, errScopeChanged}, {"above ceiling", []string{"superior-uid"}, errScopeDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			choices := panelChoiceSet{"templates:use": tc.ids}
			if _, err := preparePanelSelections(ctx, tx, actor, "build", proposed, &choices, live); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := tx.ExecContext(ctx, "UPDATE workload_permission_targets SET target_uid='superior-uid' WHERE role_name='build'"); err != nil {
		t.Fatal(err)
	}
	if _, err := preparePanelSelections(ctx, tx, actor, "build", nil, nil, live); !errors.Is(err, errScopeDenied) {
		t.Fatalf("removed superior selection %v", err)
	}
}

func TestHistoricalPanelSecurityFields(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	id := seedUser(t, store, "security-admin", "admin", "")
	pgBind(t, store, id, "admin")
	seedRole(t, store, "historical-security", "servers:security")
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	actor := &auth.User{ID: id}
	keys := []string{"servers:security"}
	if _, err := preparePanelSelections(ctx, tx, actor, "historical-security", keys, nil, panelOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := preparePanelSelections(ctx, tx, actor, "fresh-security", keys, nil, panelOptions{}); !errors.Is(err, errScopeEligibility) {
		t.Fatalf("fresh unselected security %v", err)
	}
	choices := panelChoiceSet{"servers:security": {"runAsUser"}}
	live := panelOptions{Options: map[string][]fleetTargetOption{"servers:security": {{ID: "runAsUser"}}}}
	next, err := preparePanelSelections(ctx, tx, actor, "historical-security", keys, &choices, live)
	if err != nil {
		t.Fatal(err)
	}
	if err := savePanelSelections(ctx, tx, "historical-security", next); err != nil {
		t.Fatal(err)
	}
	raw, err := readTargetSelections(ctx, tx, "historical-security")
	if err != nil || !slices.Equal(raw["servers:security"], []string{"runAsUser"}) {
		t.Fatalf("stored choices %v, %v", raw, err)
	}
}
