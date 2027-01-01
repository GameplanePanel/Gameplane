package handlers

import (
	"net/http"
	"strconv"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// The primary admin must be able to remove a namespaced workload grant while its cluster is unreachable.
func TestRemoteBindings_PrimaryAdminRevokesNamespacedGrantWhileClusterIsOffline(t *testing.T) {
	r, store, _, id, reg := remoteBindingFixture(t)
	createRemoteRole(t, r, "namespace-reader", []string{"servers:read"})
	ns := scope.DefaultNamespace
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id, role_name, binding_kind, cluster, namespace, registration_uid, namespace_uid) VALUES (?, ?, 'workload', 'remote', ?, 'remote-generation', ?)`,
		id, "namespace-reader", ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	remote, _ := reg.Get("remote")
	remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(_ ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServiceUnavailable("cluster unreachable")
	})
	base := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
	preview := rawBindingRequest(t, r, http.MethodPost, base+"/preview", addBindingReq{Operation: "revoke", RoleName: "namespace-reader", Namespace: ns, Cluster: "remote"})
	if preview.Code != http.StatusOK {
		t.Fatalf("revoke preview while offline: status %d %s", preview.Code, preview.Body)
	}
	rr := remoteBindingRequest(t, r, http.MethodDelete, base+"/namespace-reader/"+ns+"?cluster=remote", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("revoke while offline: status %d %s", rr.Code, rr.Body)
	}
	var left int
	if err := store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM user_role_bindings WHERE user_id=? AND binding_kind='workload'`, id).Scan(&left); err != nil || left != 0 {
		t.Fatalf("workload bindings left=%d err=%v", left, err)
	}

	// A delegate holding the revoke duty still needs the live target.
	seedRole(t, store, "binding-delegate", "bindings:read", "scopeRoles:read", "bindings:revoke")
	delegate := seedUser(t, store, "delegate", "binding-delegate", "")
	if err := store.SetClusterRoleBinding(t.Context(), nil, delegate, scope.DefaultCluster, "binding-delegate"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id, role_name, binding_kind, cluster, namespace, registration_uid, namespace_uid) VALUES (?, 'namespace-reader', 'workload', 'local', ?, 'local-generation', ?)`,
		id, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	delegated, _ := bindingTestRouter(t, store, delegate, reg)
	home, _ := reg.Get(scope.DefaultCluster)
	home.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(action ktesting.Action) (bool, runtime.Object, error) {
		if action.(ktesting.GetAction).GetName() != ns {
			return false, nil, nil
		}
		return true, nil, apierrors.NewServiceUnavailable("cluster unreachable")
	})
	refused := rawBindingRequest(t, delegated, http.MethodPost, base+"/preview", addBindingReq{Operation: "revoke", RoleName: "namespace-reader", Namespace: ns, Cluster: scope.DefaultCluster})
	if refused.Code != http.StatusServiceUnavailable {
		t.Fatalf("delegate revoke preview while offline: status %d %s", refused.Code, refused.Body)
	}
}
