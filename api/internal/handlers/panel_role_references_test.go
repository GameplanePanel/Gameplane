package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestRoleCreationCannotReattachOrphanedState(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("PRAGMA foreign_keys=OFF")
	holder := seedUser(t, store, "orphan-holder", "orphan-user", "")
	exec(`INSERT INTO user_role_bindings(user_id,role_name,binding_kind) VALUES(?,'orphan-binding','legacy')`, holder)
	exec(`INSERT INTO role_permissions(role_name,permission) VALUES('orphan-permission','users:manage')`)
	exec(`INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES('orphan-selection','servers:security','fsGroup')`)
	exec(`INSERT INTO workload_role_scopes(role_name,cluster,namespace,registration_uid,namespace_uid) VALUES('orphan-scope','remote','*','old','')`)
	exec(`INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES('orphan-inheritance','administrator')`)
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	for _, name := range []string{"orphan-user", "orphan-binding", "orphan-permission", "orphan-selection", "orphan-scope", "orphan-inheritance"} {
		body := map[string]any{"operation": "create", "name": name, "permissions": []string{"servers:inventory"}}
		for _, path := range []string{"/roles/permissions/issuance-preview", "/roles", "/scope-roles/preview" + query, "/scope-roles" + query} {
			rec := rawBindingRequest(t, h, http.MethodPost, path, body)
			if rec.Code != http.StatusConflict {
				t.Fatalf("create %s at %s: got %d %s, want conflict", name, path, rec.Code, rec.Body)
			}
		}
	}
	var records, created int
	err := store.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users WHERE role='orphan-user') +
		(SELECT COUNT(*) FROM user_role_bindings WHERE role_name='orphan-binding') +
		(SELECT COUNT(*) FROM role_permissions WHERE role_name='orphan-permission') +
		(SELECT COUNT(*) FROM workload_permission_targets WHERE role_name='orphan-selection') +
		(SELECT COUNT(*) FROM workload_role_scopes WHERE role_name='orphan-scope') +
		(SELECT COUNT(*) FROM workload_role_inheritance WHERE role_name='orphan-inheritance'),
		(SELECT COUNT(*) FROM roles WHERE name LIKE 'orphan-%')`).Scan(&records, &created)
	if err != nil || records != 6 || created != 0 {
		t.Fatalf("orphaned state %d re-created roles %d: %v", records, created, err)
	}
}

func TestRoleDeletionPreservesUnboundAndLegacyReferences(t *testing.T) {
	roleReferenceCases(t, newTestStore(t))
}

func roleReferenceCases(t *testing.T, store *db.Store) {
	t.Helper()
	ctx := t.Context()
	reg := bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	for _, name := range []string{"unbound", "legacy", "malformed", "unused"} {
		seedRole(t, store, name, "servers:inventory")
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES('malformed','administrator')`); err != nil {
		t.Fatal(err)
	}
	commitScopeRole(t, h, "create", "scoped-free", query, map[string]any{"serverRoleIds": []string{"viewer"}})
	commitScopeRole(t, h, "delete", "scoped-free", query, map[string]any{})
	commitScopeRole(t, h, "create", "scoped", query, map[string]any{"permissions": []string{"servers:inventory"}})
	holder := seedUser(t, store, "holder", "unbound", "")
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,binding_kind) VALUES(?,'legacy','legacy'),(?,'scoped','legacy')`, holder, holder); err != nil {
		t.Fatal(err)
	}
	list := rawBindingRequest(t, h, http.MethodGet, "/roles", nil)
	if list.Code != 200 {
		t.Fatal(list.Code, list.Body.String())
	}
	for _, name := range []string{"unbound", "legacy", "malformed"} {
		assertPanelRoleActions(t, list.Body.Bytes(), name, true, false)
		if rec := rawBindingRequest(t, h, http.MethodDelete, "/roles/"+name, nil); rec.Code != http.StatusConflict {
			t.Fatalf("delete %s: %d %s", name, rec.Code, rec.Body)
		}
	}
	assertPanelRoleActions(t, list.Body.Bytes(), "unused", true, true)
	if rec := rawBindingRequest(t, h, http.MethodDelete, "/roles/unused", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unused: %d %s", rec.Code, rec.Body)
	}
	roles := rawBindingRequest(t, h, http.MethodGet, "/scope-roles"+query, nil)
	var items []scopeRoleProjection
	if roles.Code != 200 || json.Unmarshal(roles.Body.Bytes(), &items) != nil {
		t.Fatalf("scope roles: %d %s", roles.Code, roles.Body)
	}
	found := false
	for _, item := range items {
		if item.Name == "scoped" {
			found = true
			if item.Deletable {
				t.Fatal("legacy binding advertised a deletable scope role")
			}
		}
	}
	if !found {
		t.Fatal("missing scope role")
	}
	body := map[string]any{"name": "scoped", "operation": "delete"}
	if rec := rawBindingRequest(t, h, http.MethodPost, "/scope-roles/preview"+query, body); rec.Code != http.StatusConflict {
		t.Fatalf("delete assigned scoped role: %d %s", rec.Code, rec.Body)
	}
	var count int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM roles WHERE name IN ('unbound','legacy','scoped','malformed')").Scan(&count); err != nil || count != 4 {
		t.Fatalf("retained %d roles: %v", count, err)
	}
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM workload_role_inheritance WHERE role_name='malformed' AND server_role_id='administrator'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("inherited role disappeared: count %d, %v", count, err)
	}
}

func TestDelegatedRoleCreationCannotActivateReservedSSOAssignments(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "author", "roles:read", "roles:create", "servers:inventory")
	actor := seedUser(t, store, "creator", "author", "")
	pgBind(t, store, actor, "author")
	delegate, _ := bindingTestRouter(t, store, actor, reg)
	admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	const raw = `{"providers":[{"name":"corporate","kind":"oidc","enabled":true,"issuer":"https://oidc.example.org","clientID":"test",
		"roleRules":[{"group":"staff","role":"staff-read"}],"defaultRole":"staff-default"}],
		"helmOverride":{"roleRules":[{"group":"ops","role":"helm-read"}],"defaultRole":"deny"}}`
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO config(key,value,updated_at) VALUES('auth',?,?)", raw, db.NowTimestamp()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"staff-read", "staff-default", "helm-read", "deny"} {
		body := map[string]any{"name": name, "operation": "create", "permissions": []string{"servers:inventory"}}
		for _, path := range []string{"/roles/permissions/issuance-preview", "/roles"} {
			rec := rawBindingRequest(t, delegate, http.MethodPost, path, body)
			want := http.StatusForbidden
			if name == "deny" {
				want = http.StatusOK
				if path == "/roles" {
					want = http.StatusCreated
				}
			}
			if rec.Code != want || strings.Contains(rec.Body.String(), "corporate") {
				t.Fatalf("create reserved %s %s: %d %s want %d", name, path, rec.Code, rec.Body, want)
			}
		}
		if name != "deny" {
			if rec := rawBindingRequest(t, admin, http.MethodPost, "/roles", body); rec.Code != 201 {
				t.Fatalf("primary provisioning %s: %d %s", name, rec.Code, rec.Body)
			}
		}
	}
	list := rawBindingRequest(t, admin, http.MethodGet, "/roles", nil)
	if list.Code != 200 || strings.Contains(list.Body.String(), "corporate") {
		t.Fatal(list.Code, list.Body.String())
	}
	for _, name := range []string{"staff-read", "staff-default", "helm-read", "deny"} {
		assertPanelRoleActions(t, list.Body.Bytes(), name, true, name == "deny")
	}
}
