package handlers

import (
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A scope role declared on a replaced namespace must be removable, and its name must be free again afterwards.
func TestScopeRoleOnReplacedNamespaceCanBeDeleted(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	const role = "match-staff"
	commitScopeRole(t, router, "create", role, query, map[string]any{"permissions": []string{"servers:inventory"}})
	const localRole = "local-staff"
	localQuery := "?cluster=local&namespace=" + ns
	commitScopeRole(t, router, "create", localRole, localQuery, map[string]any{"permissions": []string{"servers:inventory"}})

	// Recreate the namespace under a new UID, so the declaration no longer matches the live target.
	remote, _ := reg.Get("remote")
	remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(action ktesting.Action) (bool, runtime.Object, error) {
		if action.(ktesting.GetAction).GetName() != ns {
			return false, nil, nil
		}
		return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "replaced-uid"}}, nil
	})
	commitScopeRole(t, router, "delete", role, query, map[string]any{})
	commitScopeRole(t, router, "create", role, query, map[string]any{"permissions": []string{"servers:inventory"}})

	// Only the primary administrator may remove an orphaned declaration.
	seedRole(t, store, "scope-cleaner", "scopeRoles:read", "scopeRoles:delete")
	delegate := seedUser(t, store, "delegate", "scope-cleaner", "")
	if err := store.SetClusterRoleBinding(t.Context(), nil, delegate, scope.DefaultCluster, "scope-cleaner"); err != nil {
		t.Fatal(err)
	}
	delegated, _ := bindingTestRouter(t, store, delegate, reg)
	home, _ := reg.Get(scope.DefaultCluster)
	home.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(action ktesting.Action) (bool, runtime.Object, error) {
		if action.(ktesting.GetAction).GetName() != ns {
			return false, nil, nil
		}
		return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "replaced-uid"}}, nil
	})
	refused := rawBindingRequest(t, delegated, http.MethodPost, "/scope-roles/preview"+localQuery, map[string]any{"name": localRole, "operation": "delete"})
	if refused.Code != http.StatusForbidden {
		t.Fatalf("delegate delete of an orphaned role: status %d %s", refused.Code, refused.Body)
	}
}
