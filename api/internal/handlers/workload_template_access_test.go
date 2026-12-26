package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func saveScopeTestPublication(t *testing.T, store *db.Store, c sa.Candidate, change access.PublicationChange, epoch int64) {
	t.Helper()
	ctx := t.Context()
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	p, err := access.ReadPublication(ctx, tx, c.Identity)
	if err != nil {
		t.Fatal(err)
	}
	p, err = p.Propose(c, change, epoch)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.SavePublication(ctx, tx, p); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// Scope delegation covers future servers too, including when no current
// workload happens to expose the template's approved actions.
func TestScopeDelegationIncludesAllTemplateContributions(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	lead := seedUser(t, store, "scope-lead", assignedServersOnly, "")
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	const origin = "oci:registry.example/arena#published"
	const custom = "custom-reader"
	optional := sa.TemplateRoleID(origin, "moderator")
	candidate := sa.Candidate{
		Identity: origin,
		Permissions: []sa.PermissionDefinition{
			{ID: "config", Action: "files.read", Definition: "config-v1", Selector: sa.Selector{Path: "config", Mode: "subtree"}},
			{ID: "kick", Action: "players.kick", Definition: "kick-v1"},
		},
		BaseRoleAdditions:       []sa.BaseContribution{{BaseRole: sa.Viewer, Permissions: []string{"config"}}},
		BaseRoleRecommendations: []sa.BaseContribution{{BaseRole: sa.PowerUser, Permissions: []string{"config"}}},
		Roles:                   []sa.DeclaredRole{{ID: "moderator", DisplayName: "Moderator", Permissions: []string{"kick"}}},
	}
	saveScopeTestPublication(t, store, candidate, access.PublicationChange{Operation: "approve"}, 1)
	saveScopeTestPublication(t, store, candidate, access.PublicationChange{Operation: "activate-recommendation", Base: sa.PowerUser}, 2)
	raw, err := json.Marshal([]sa.Grant{{Action: "files.read", TemplatePermission: &sa.PermissionReference{Template: origin, ID: "config", Definition: "config-v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO server_access_roles(id,name,grants) VALUES (?,?,?)", custom, "Config reader", string(raw)); err != nil {
		t.Fatal(err)
	}
	commitScopeRole(t, admin, "create", "scope-leads", query, map[string]any{
		"permissions":   []string{"scopeRoles:read", "scopeRoles:create", "bindings:read", "bindings:assign"},
		"serverRoleIds": []string{sa.Viewer, sa.PowerUser, custom},
	})
	path := "/users/" + strconv.FormatInt(lead, 10) + "/bindings"
	req := addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "scope-leads"}
	if rr := remoteBindingRequest(t, admin, http.MethodPost, path, req); rr.Code != http.StatusCreated {
		t.Fatal(rr.Code, rr.Body.String())
	}
	delegate, _ := bindingTestRouter(t, store, lead, reg)
	check := func(id string, allowed bool) {
		t.Helper()
		rr := rawBindingRequest(t, delegate, http.MethodGet, "/scope-roles/options"+query, nil)
		var opts scopeOptions
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &opts) != nil {
			t.Fatalf("options: %d %s", rr.Code, rr.Body)
		}
		if slices.ContainsFunc(opts.ServerRoles, func(role scopeRoleOption) bool { return role.ID == id }) != allowed {
			t.Fatalf("transfer options for %s, expected allowed=%v", id, allowed)
		}
		body := map[string]any{"name": "forwarded", "operation": "create", "serverRoleIds": []string{id}}
		want := http.StatusForbidden
		if allowed {
			want = http.StatusOK
		}
		rr = rawBindingRequest(t, delegate, http.MethodPost, "/scope-roles/preview"+query, body)
		if rr.Code != want {
			t.Fatalf("preview for %s: %d %s, want %d", id, rr.Code, rr.Body, want)
		}
	}
	check(optional, false)
	for _, id := range []string{sa.Viewer, sa.PowerUser, custom} {
		check(id, true)
	}
	// The same Block applies to declared, activated and explicitly selected
	// grants, even after reapproval of a narrower definition.
	mask, err := json.Marshal([]sa.Selector{{Template: origin, Definition: "config-v1", Path: "config/public/held.txt", Mode: "exact"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES ('held',?,'remote','remote-generation',?,?,'','','files.read',?)`, lead, ns, "uid-"+ns, string(mask)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{sa.Viewer, sa.PowerUser, custom} {
		check(id, false)
	}
	candidate.Permissions[0].Definition = "config-v2"
	candidate.Permissions[0].Selector.Path = "config/public"
	saveScopeTestPublication(t, store, candidate, access.PublicationChange{Operation: "reapprove", ID: "config"}, 3)
	for _, id := range []string{sa.Viewer, sa.PowerUser, custom} {
		check(id, false)
	}
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM access_blocks WHERE id='held'"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{sa.Viewer, sa.PowerUser, custom} {
		check(id, true)
	}
	candidate.Permissions = append(candidate.Permissions, sa.PermissionDefinition{ID: "delegate", Action: "members.invite", Definition: "invite-v1"})
	candidate.BaseRoleAdditions[0].Permissions = []string{"delegate"}
	saveScopeTestPublication(t, store, candidate, access.PublicationChange{Operation: "approve"}, 4)
	check(sa.Viewer, false)
	check(sa.PowerUser, true)
	candidate.Permissions[0].Definition = "config-v3"
	candidate.Permissions[0].Selector.Path = "."
	saveScopeTestPublication(t, store, candidate, access.PublicationChange{Operation: "reapprove", ID: "config"}, 5)
	check(custom, false)
}

func TestScopeTransferRequiresTheCompleteViewAndRole(t *testing.T) {
	kick := inheritedRole{ID: "kick", Grants: []sa.Grant{{Action: "players.kick"}}}
	view := inheritedRole{ID: "views", Grants: []sa.Grant{{Action: "server.view"}, {Action: "players.roster"}}}
	if canConveyServerRole([]inheritedRole{kick}, kick) || canConveyServerRole([]inheritedRole{view}, kick) {
		t.Fatal("membership in a role with no effective view supplied missing authority")
	}
	if !canConveyServerRole([]inheritedRole{kick, view}, kick) {
		t.Fatal("separately supplied views did not count")
	}
	// An optional role can disappear independently of another optional role
	// from the same publisher on future matching installations.
	kick.Template = "verified-game"
	other := kick
	other.ID = "unheld-role"
	if canConveyServerRole([]inheritedRole{kick, view}, other) {
		t.Fatal("distinct optional role identities treated as interchangeable")
	}
	manager := inheritedRole{ID: "boss", Grants: []sa.Grant{{Action: "server.view"}, {Action: "members.view"}, {Action: "members.invite"}}}
	if canConveyServerRole([]inheritedRole{manager}, manager) {
		t.Fatal("scope delegated a membership manager")
	}
}
