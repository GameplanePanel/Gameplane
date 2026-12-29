package handlers

import (
	"encoding/json"
	"slices"
	"testing"
)

func roleByName(t *testing.T, base, name string) roleDTO {
	t.Helper()
	status, body := doReq(t, "GET", base+"/roles", nil)
	if status != 200 {
		t.Fatalf("list roles: want 200 got %d body=%s", status, body)
	}
	var roles []roleDTO
	if err := json.Unmarshal(body, &roles); err != nil {
		t.Fatalf("decode roles: %v", err)
	}
	for _, r := range roles {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("role %q missing", name)
	return roleDTO{}
}

// An edited built-in role keeps reporting what it shipped with, and saving
// those values through the ordinary PATCH restores it.
func TestRoles_BuiltinDefaultsRestoreEditedRole(t *testing.T) {
	srv, _ := newRolesServer(t)
	shipped := roleByName(t, srv.URL, "operator")
	if shipped.Defaults == nil || shipped.Defaults.Description != shipped.Description ||
		!slices.Equal(shipped.Defaults.Permissions, shipped.Permissions) {
		t.Fatalf("fresh operator differs from its defaults: %+v", shipped)
	}

	status, body := doReq(t, "PATCH", srv.URL+"/roles/operator", map[string]any{
		"description": "Edited", "permissions": []string{"servers:read"},
	})
	if status != 200 {
		t.Fatalf("edit: want 200 got %d body=%s", status, body)
	}
	edited := roleByName(t, srv.URL, "operator")
	if !slices.Equal(edited.Permissions, []string{"servers:read"}) || edited.Defaults == nil {
		t.Fatalf("unexpected edited role: %+v", edited)
	}

	status, body = doReq(t, "PATCH", srv.URL+"/roles/operator", map[string]any{
		"description": edited.Defaults.Description, "permissions": edited.Defaults.Permissions,
	})
	if status != 200 {
		t.Fatalf("reset: want 200 got %d body=%s", status, body)
	}
	reset := roleByName(t, srv.URL, "operator")
	if reset.Description != shipped.Description || !slices.Equal(reset.Permissions, shipped.Permissions) {
		t.Errorf("reset role = %+v, want %+v", reset, shipped)
	}
}

func TestRoles_DefaultsOnlyOnEditableBuiltins(t *testing.T) {
	srv, store := newRolesServer(t)
	seedRole(t, store, "support", "servers:read")
	if roleByName(t, srv.URL, "viewer").Defaults == nil {
		t.Error("viewer has no defaults")
	}
	for _, name := range []string{"admin", assignedServersOnly, "support"} {
		if d := roleByName(t, srv.URL, name).Defaults; d != nil {
			t.Errorf("%s defaults = %+v, want none", name, d)
		}
	}
}
