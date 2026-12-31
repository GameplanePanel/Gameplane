package handlers

import (
	"errors"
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
	remoteReader := func(key string) *auth.User { return inventoryUser("remote", scope.DefaultNamespace, key) }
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
		{"stored creation grant", "/fleet/placements", remoteReader("servers:create"), silent, true},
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
			got := readFleetAs[any](t, reg, tc.user, tc.path)
			if got.Partial != tc.partial {
				t.Fatalf("partial=%t issues=%+v, want partial=%t", got.Partial, got.Issues, tc.partial)
			}
			want := []fleetIssue{}
			if tc.partial {
				want = append(want, *fleetSafeIssue("", "", "unavailable"))
			}
			if len(got.Issues) != len(want) || len(want) == 1 && got.Issues[0] != want[0] {
				t.Fatalf("issues=%+v, want %+v", got.Issues, want)
			}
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
			if got.Partial != tc.partial {
				t.Fatalf("partial=%t issues=%+v, want partial=%t", got.Partial, got.Issues, tc.partial)
			}
			for _, issue := range got.Issues {
				if issue.Cluster != "" || issue.Namespace != "" {
					t.Fatalf("named the lost scope: %+v", issue)
				}
			}
		})
	}
}
