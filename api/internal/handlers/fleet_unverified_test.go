package handlers

import (
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// Totals that leave out a cluster must say so, even when the cluster does not
// confirm its identity. The answer never names that cluster, and a caller
// without a grant there learns nothing.
func TestFleetUnverifiedClusterIsPartial(t *testing.T) {
	silent := errors.New("private upstream failure")
	gone := apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, scope.DefaultNamespace)
	admin := func() *auth.User { return &auth.User{ID: 42, Role: "admin"} }
	local := func() *auth.User { return inventoryUser("local", scope.DefaultNamespace, "servers:read") }
	// Authentication could not verify this grant either, so it is not in the
	// caller's permissions while the request runs.
	remoteReader := func(key string, more ...string) *auth.User {
		u := inventoryUser("remote", scope.DefaultNamespace, key)
		for _, other := range more {
			u.Perms["remote"][scope.DefaultNamespace][other] = struct{}{}
		}
		return u
	}
	for _, tc := range []struct {
		name, path string
		user       *auth.User
		err        error
		partial    bool
	}{
		{"servers", "/fleet/servers", admin(), silent, true},
		{"backups", "/fleet/backups", admin(), silent, true},
		{"placements", "/fleet/placements", admin(), silent, true},
		{"missing namespace", "/fleet/servers", admin(), gone, false},
		{"placement in a missing namespace", "/fleet/placements", admin(), gone, false},
		{"stored server grant", "/fleet/servers", remoteReader("servers:read"), silent, true},
		{"stored creation grant", "/fleet/placements", remoteReader("servers:create", "templates:use"), silent, true},
		{"stored grant for another duty", "/fleet/placements", remoteReader("servers:read"), silent, false},
		{"stored grant in a missing namespace", "/fleet/servers", remoteReader("servers:read"), gone, false},
		{"stored grant for an earlier namespace", "/fleet/servers", remoteReader("servers:read"), nil, false},
		{"stored grant with an exact filter", "/fleet/servers?cluster=remote", remoteReader("servers:read"), silent, false},
		{"no grant there", "/fleet/servers", local(), silent, false},
		{"exact filter", "/fleet/servers?cluster=remote", admin(), silent, false},
		{"unknown cluster", "/fleet/servers?cluster=missing", admin(), silent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := fleetTestClient()
			remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
				if tc.err != nil {
					return true, nil, tc.err
				}
				return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "replacement"}}, nil
			})
			reg := clusterTestRegistry(fleetTestClient(newCluster("remote", nil, nil)))
			reg.Set("remote", remote)
			wantUnnamedPartial(t, readFleetAs[any](t, reg, tc.user, tc.path), tc.partial)
		})
	}
}

// A cluster can stop answering after its rows were read. They are dropped, so
// the answer must be partial, unless the namespace is proven to be gone or the
// caller has no access there.
func TestFleetClusterLostAfterReadIsPartial(t *testing.T) {
	silent := errors.New("private upstream failure")
	gone := apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, scope.DefaultNamespace)
	for _, tc := range []struct {
		name    string
		user    *auth.User
		err     error
		partial bool
	}{
		{"administrator", &auth.User{ID: 42, Role: "admin"}, silent, true},
		{"verified grant", inventoryUser("remote", scope.DefaultNamespace, "servers:read"), silent, true},
		{"404 from a gateway", &auth.User{ID: 42, Role: "admin"}, &apierrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonNotFound, Code: 404}}, true},
		{"namespace removed", &auth.User{ID: 42, Role: "admin"}, gone, false},
		{"no grant there", inventoryUser("local", scope.DefaultNamespace, "servers:read"), silent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var listed atomic.Bool
			remote := fleetTestClient()
			remote.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				listed.Store(true)
				return false, nil, nil
			})
			remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
				return listed.Load(), nil, tc.err
			})
			reg := clusterTestRegistry(fleetTestClient(newCluster("remote", nil, nil)))
			reg.Set("remote", remote)
			got := readFleetAs[any](t, reg, tc.user, "/fleet/servers")
			if !listed.Load() {
				t.Fatal("the remote cluster was never read")
			}
			wantUnnamedPartial(t, got, tc.partial)
		})
	}
}

// The answer carries exactly one issue without a name, or none at all.
func wantUnnamedPartial(t *testing.T, got fleetResult[any], partial bool) {
	t.Helper()
	want := []fleetIssue{}
	if partial {
		want = append(want, *fleetSafeIssue("", "", "unavailable"))
	}
	if got.Partial != partial || !slices.Equal(got.Issues, want) {
		t.Fatalf("partial=%t issues=%+v, want partial=%t issues=%+v", got.Partial, got.Issues, partial, want)
	}
}

// Stored grants past the lookup limit are never checked, so the answer can't
// claim to be complete, even if every checked grant turns out to be void.
func TestFleetStoredGrantsBeyondLimitArePartial(t *testing.T) {
	previous := scope.AllowedNamespaces
	t.Cleanup(func() { scope.AllowedNamespaces = previous })
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("limit+%d", extra), func(t *testing.T) {
			user := inventoryUser("remote", scope.DefaultNamespace, "servers:create")
			scope.AllowedNamespaces = nil
			for i := range fleetMaxScopes + extra {
				ns := fmt.Sprintf("games-%d", i)
				scope.AllowedNamespaces = append(scope.AllowedNamespaces, ns)
				user.Perms["remote"][ns] = map[string]struct{}{"servers:create": {}, "templates:use": {}}
			}
			remote := fleetTestClient()
			remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
				name := a.(clienttesting.GetAction).GetName()
				return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "replacement"}}, nil
			})
			reg := clusterTestRegistry(fleetTestClient(newCluster("remote", nil, nil)))
			reg.Set("remote", remote)
			wantUnnamedPartial(t, readFleetAs[any](t, reg, user, "/fleet/placements"), extra > 0)
		})
	}
}
