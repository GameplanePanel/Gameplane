package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// seedOrphanedReference reproduces a row left by a legacy SQLite installation.
// The first parameter of write is the missing key. On PostgreSQL, remove only
// its foreign key in this test schema and restore the original definition
// before commit. NOT VALID exempts the existing orphan but enforces new writes.
func seedOrphanedReference(t *testing.T, store *db.Store, table, column, write string, missing, probe any, args ...any) {
	t.Helper()
	ctx := t.Context()
	if store.Driver == "sqlite" {
		var enabled bool
		if err := store.DB.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
			t.Fatal(err)
		}
		if enabled {
			if _, err := store.DB.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := store.DB.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
					t.Fatal(err)
				}
			}()
		}
		if _, err := store.DB.ExecContext(ctx, write, append([]any{missing}, args...)...); err != nil {
			t.Fatal(err)
		}
		return
	}
	tx, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var drop, restore string
	err = tx.QueryRowContext(ctx, `SELECT
		format('ALTER TABLE %s DROP CONSTRAINT %I', c.conrelid::regclass, c.conname),
		format('ALTER TABLE %s ADD CONSTRAINT %I %s NOT VALID', c.conrelid::regclass, c.conname, pg_get_constraintdef(c.oid))
		FROM pg_constraint c JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=ANY(c.conkey)
		WHERE c.contype='f' AND c.connamespace=current_schema()::regnamespace
		AND c.conrelid=?::text::regclass AND a.attname=?`, table, column).Scan(&drop, &restore)
	if err != nil {
		t.Fatalf("find foreign key for %s.%s: %v", table, column, err)
	}
	exec := func(query string, values ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, values...); err != nil {
			t.Fatal(err)
		}
	}
	exec(drop)
	exec(write, append([]any{missing}, args...)...)
	exec(restore)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Try a different missing key so a unique constraint cannot mask a
	// missing foreign key. Handlers run with all constraints in effect.
	_, err = store.DB.ExecContext(ctx, write, append([]any{probe}, args...)...)
	var state interface{ SQLState() string }
	if !errors.As(err, &state) || state.SQLState() != "23503" {
		t.Fatalf("expected foreign key violation for %s.%s: %v", table, column, err)
	}
}

func TestRoleCreationCannotReattachOrphanedState(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	holder := seedUser(t, store, "orphan-holder", "orphan-user", "")
	seed := func(table, role, fields string, args ...any) {
		t.Helper()
		seedOrphanedReference(t, store, table, "role_name", "INSERT INTO "+table+fields, role, "missing-probe", args...)
	}
	seed("user_role_bindings", "orphan-binding", "(role_name,user_id,binding_kind) VALUES(?,?,'legacy')", holder)
	seed("role_permissions", "orphan-permission", "(role_name,permission) VALUES(?,'users:manage')")
	seed("workload_permission_targets", "orphan-selection", "(role_name,permission,target_uid) VALUES(?,'servers:security','fsGroup')")
	seed("workload_role_scopes", "orphan-scope", "(role_name,cluster,namespace,registration_uid,namespace_uid) VALUES(?,'remote','*','old','')")
	seed("workload_role_inheritance", "orphan-inheritance", "(role_name,server_role_id) VALUES(?,'administrator')")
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
