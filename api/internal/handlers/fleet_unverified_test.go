package handlers

import (
	"errors"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
		{"no grant there", "/fleet/servers", local(), silent, false},
		{"exact filter", "/fleet/servers?cluster=remote", admin(), silent, false},
		{"unknown cluster", "/fleet/servers?cluster=missing", admin(), silent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := fleetTestClient()
			remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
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
