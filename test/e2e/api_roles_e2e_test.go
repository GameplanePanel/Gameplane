//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestAPI_CustomRole_Lifecycle exercises creating a custom role, assigning
// it to a user, the in-use delete guard, and finally deleting the role
// once it's unused.
func TestAPI_CustomRole_Lifecycle(t *testing.T) {
	t.Parallel()

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	admin.retryMutationLimit = true

	roleName := fmt.Sprintf("e2e-support-%d", time.Now().UnixNano())

	// Create a read-only custom role.
	resp, body, err := admin.Post("/roles", map[string]any{
		"name":        roleName,
		"description": "Read-only helper",
		"permissions": []string{"servers:read", "backups:read"},
	})
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create role status=%d body=%s", resp.StatusCode, string(body))
	}
	roleRemoved := false
	t.Cleanup(func() {
		if !roleRemoved {
			checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+roleName, nil, http.StatusNoContent)
		}
	})

	// It shows up in the listing.
	listResp, listBody, err := admin.Get("/roles")
	if err != nil {
		t.Fatalf("list roles: %v", err)
	}
	defer func() { _ = listResp.Body.Close() }()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(listBody), roleName) {
		t.Fatalf("custom role not in listing: %s", string(listBody))
	}

	// Reject the wildcard / unknown permissions on a custom role.
	checkedWorkloadRequest(t, admin, http.MethodPost, "/roles", map[string]any{
		"name": "e2e-bad", "permissions": []string{"*"},
	}, http.StatusBadRequest)

	// Assign the role to a user.
	supportName, supportPW, supportID := envInstance.CreateUser(t, admin, roleName, "e2e-support-user")
	userRemoved := false
	t.Cleanup(func() {
		if !userRemoved {
			checkedWorkloadRequest(t, admin, http.MethodDelete, "/users/"+supportID, nil, http.StatusNoContent)
		}
	})

	support := envInstance.APIClient(t, supportName, supportPW)
	support.retryMutationLimit = true
	defer support.Close()

	// The read-only role can read servers but not write them.
	checkedWorkloadRequest(t, support, http.MethodGet, "/servers", nil, http.StatusOK)
	checkedWorkloadRequest(t, support, http.MethodPost, "/servers", map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer",
		"metadata": map[string]any{"name": "e2e-support-nope", "namespace": "gameplane-games"},
		"spec":     map[string]any{"templateRef": map[string]any{"name": "nope"}},
	}, http.StatusForbidden)

	// A role assigned to a user can't be deleted.
	checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+roleName, nil, http.StatusConflict)

	// Once the user is gone, the role deletes cleanly.
	checkedWorkloadRequest(t, admin, http.MethodDelete, "/users/"+supportID, nil, http.StatusNoContent)
	userRemoved = true
	checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+roleName, nil, http.StatusNoContent)
	roleRemoved = true
}

// TestAPI_BuiltinRole_Immutable proves the seeded roles are protected: the
// admin role can't be edited and no built-in role can be deleted.
func TestAPI_BuiltinRole_Immutable(t *testing.T) {
	t.Parallel()

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	admin.retryMutationLimit = true
	defer admin.Close()

	checkedWorkloadRequest(t, admin, http.MethodPatch, "/roles/admin", map[string]any{
		"permissions": []string{"servers:read"},
	}, http.StatusBadRequest)
	for _, name := range []string{"admin", "operator", "viewer"} {
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+name, nil, http.StatusBadRequest)
	}
}

// TestAPI_PerNamespaceBinding_GrantsScopedAccess proves that a per-namespace
// role binding authorizes namespaced writes in that namespace, while a
// namespace binding never confers cluster-scoped authority.
func TestAPI_PerNamespaceBinding_GrantsScopedAccess(t *testing.T) {
	t.Parallel()

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	admin.retryMutationLimit = true

	const tmplName = "e2e-binding-tmpl"
	applyBusyboxTemplate(t, tmplName)

	viewerName, viewerPW, viewerID := envInstance.CreateUser(t, admin, "viewer", "e2e-binding")
	t.Cleanup(func() {
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/users/"+viewerID, nil, http.StatusNoContent)
	})

	// As a plain viewer, creating a server is forbidden.
	viewer := envInstance.APIClient(t, viewerName, viewerPW)
	viewer.retryMutationLimit = true
	defer viewer.Close()
	gsSpec := func(name string) map[string]any {
		return map[string]any{
			"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer",
			"metadata": map[string]any{"name": name, "namespace": "gameplane-games"},
			"spec":     map[string]any{"templateRef": map[string]any{"name": tmplName}},
		}
	}
	checkedWorkloadRequest(t, viewer, http.MethodPost, "/servers", gsSpec("e2e-binding-denied"), http.StatusForbidden)

	role := fmt.Sprintf("namespace-writer-%d", time.Now().UnixNano())
	createE2EWorkloadRole(t, admin, role, "local", "gameplane-games", []string{"servers:read", "servers:write"})
	assignE2EWorkloadRole(t, admin, viewerID, role, "local", "gameplane-games")

	gsName := fmt.Sprintf("e2e-binding-ok-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace("gameplane-games").
			Delete(context.Background(), gsName, metav1.DeleteOptions{})
	})
	// The same cookie now authorizes the namespaced write.
	checkedWorkloadRequest(t, viewer, http.MethodPost, "/servers", gsSpec(gsName), http.StatusCreated)
	// But a cluster-scoped action stays denied — a namespace binding never
	// grants cluster authority.
	checkedWorkloadRequest(t, viewer, http.MethodPost, "/users", map[string]string{
		"username": "e2e-binding-should-not", "password": "irrelevant-pw-1234567", "role": "viewer",
	}, http.StatusForbidden)

	// Removing the binding restores the original refusal with the same cookie.
	revokeE2EWorkloadRole(t, admin, viewerID, role, "local", "gameplane-games")
	checkedWorkloadRequest(t, viewer, http.MethodPost, "/servers", gsSpec(gsName), http.StatusForbidden)
}
