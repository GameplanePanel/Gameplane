package handlers

import (
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// The wildcard is never grantable to a custom role, whoever asks.
func TestRolesPriv_CreateWildcardRejected(t *testing.T) {
	srv, _, _ := testRoleAuthor(t, "roles:manage")
	status, body := doReq(t, "POST", srv.URL+"/roles/", map[string]any{
		"name": "rp-wildcard", "permissions": []string{"*"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("create role with *: want 400 got %d body=%s", status, body)
	}
}

// A delegated role manager can create roles with ordinary permissions but
// not with users:manage, roles:manage, config:manage or cluster:manage.
func TestRolesPriv_CreatePrivilegedPermissionGate(t *testing.T) {
	srv, store, caller := testRoleAuthor(t, "roles:manage", "servers:read", "servers:write")

	status, body := doReq(t, "POST", srv.URL+"/roles/", map[string]any{
		"name": "rp-create-priv", "permissions": []string{"servers:read", "users:manage"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("delegated create with users:manage: want 403 got %d body=%s", status, body)
	}
	if roleHasPermission(t, store, "rp-create-priv", "users:manage") {
		t.Fatal("refused role was still created with users:manage")
	}

	status, body = doReq(t, "POST", srv.URL+"/roles/", map[string]any{
		"name": "rp-create-plain", "permissions": []string{"servers:read"},
	})
	if status != http.StatusCreated {
		t.Fatalf("delegated create with ordinary permission: want 201 got %d body=%s", status, body)
	}

	bindAccountActor(t, store, caller, rbac.RoleAdmin)
	status, body = doReq(t, "POST", srv.URL+"/roles/", map[string]any{
		"name": "rp-create-admin", "permissions": []string{"users:manage"},
	})
	if status != http.StatusCreated {
		t.Fatalf("full admin create with users:manage: want 201 got %d body=%s", status, body)
	}
}

// An edit that adds a privileged permission is refused for a delegated role
// manager; ordinary edits pass; a full admin may add it.
func TestRolesPriv_UpdateAddingPrivilegedPermissionGate(t *testing.T) {
	srv, store, caller := testRoleAuthor(t, "roles:manage", "servers:read", "servers:write")
	seedRole(t, store, "rp-edit-target", "servers:read")

	for _, key := range []string{"users:manage", "config:manage", "roles:manage", "cluster:manage"} {
		status, body := doReq(t, "PATCH", srv.URL+"/roles/rp-edit-target", map[string]any{
			"permissions": []string{"servers:read", key},
		})
		if status != http.StatusForbidden {
			t.Fatalf("delegated edit adding %s: want 403 got %d body=%s", key, status, body)
		}
		if roleHasPermission(t, store, "rp-edit-target", key) {
			t.Fatalf("refused edit still granted %s", key)
		}
	}

	status, body := doReq(t, "PATCH", srv.URL+"/roles/rp-edit-target", map[string]any{
		"permissions": []string{"servers:read", "servers:write"},
	})
	if status != http.StatusOK {
		t.Fatalf("delegated ordinary edit: want 200 got %d body=%s", status, body)
	}

	bindAccountActor(t, store, caller, rbac.RoleAdmin)
	status, body = doReq(t, "PATCH", srv.URL+"/roles/rp-edit-target", map[string]any{
		"permissions": []string{"servers:read", "users:manage"},
	})
	if status != http.StatusOK {
		t.Fatalf("full admin edit adding users:manage: want 200 got %d body=%s", status, body)
	}
}

func TestRolesPriv_ExistingGrantRequiresPrimaryAuthority(t *testing.T) {
	srv, store, caller := testRoleAuthor(t, "roles:manage", "config:manage", "servers:read")
	const name = "protected-panel-settings"
	seedRole(t, store, name, "config:manage")
	for _, next := range [][]string{{"servers:read", "config:manage"}, {"servers:read"}} {
		status, body := doReq(t, http.MethodPatch, srv.URL+"/roles/"+name, map[string]any{
			"description": "Attempted edit", "permissions": next,
		})
		if status != http.StatusForbidden {
			t.Fatalf("delegated edit %v: got %d %s", next, status, body)
		}
		var description string
		if err := store.DB.QueryRowContext(t.Context(), "SELECT description FROM roles WHERE name=?", name).Scan(&description); err != nil {
			t.Fatal(err)
		}
		if description != "" || !roleHasPermission(t, store, name, "config:manage") || roleHasPermission(t, store, name, "servers:read") {
			t.Fatalf("refused edit %v changed the role", next)
		}
	}

	closed := newTestStore(t)
	_ = closed.Close()
	if allowed, err := panelRoleConveyable(t.Context(), closed.DB, name, caller); err == nil || allowed {
		t.Fatalf("unreadable role permissions: allowed=%v err=%v", allowed, err)
	}
}
