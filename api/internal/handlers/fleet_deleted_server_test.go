package handlers

import (
	"errors"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// Kubernetes removes a server's template snapshot together with the server.
// Losing both between the list and the snapshot read leaves nothing to warn
// about. A server that is still there without its snapshot must be reported.
func TestFleetServerDeletedDuringTheListIsNoWarning(t *testing.T) {
	const ns = scope.DefaultNamespace
	for _, tc := range []struct {
		name    string
		live    string // UID a second read of the server finds, empty when it is gone
		readErr error
		partial bool
	}{
		{name: "deleted"},
		{name: "replaced", live: "uid-new"},
		{name: "still-there", live: "uid-bravo", partial: true},
		{name: "unreadable", readErr: errors.New("private upstream failure"), partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			alpha, bravo := serverWithConfig("alpha", plainConfig()), serverWithConfig("bravo", plainConfig())
			alpha.SetUID("uid-alpha")
			bravo.SetUID("uid-bravo")
			alpha.SetAnnotations(nil)
			bravo.SetAnnotations(nil)
			home := fleetTestClient(catalogWithoutPasswords())
			tmpl := redactTemplate()
			pinRedactionTemplate(t, home, alpha, tmpl)
			missing := pinRedactionTemplate(t, home, bravo, tmpl).Name
			servers := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
			for _, gs := range []runtime.Object{alpha, bravo} {
				if err := home.Dynamic.(*dynamicfake.FakeDynamicClient).Tracker().Create(kube.GVRs["servers"], gs, ns); err != nil {
					t.Fatal(err)
				}
			}
			home.Typed.(*kubefake.Clientset).PrependReactor("get", "configmaps", func(a clienttesting.Action) (bool, runtime.Object, error) {
				name := a.(clienttesting.GetAction).GetName()
				if name != missing {
					return false, nil, nil
				}
				return true, nil, apierrors.NewNotFound(a.GetResource().GroupResource(), name)
			})
			home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				name := a.(clienttesting.GetAction).GetName()
				switch {
				case name != "bravo":
					return false, nil, nil
				case tc.readErr != nil:
					return true, nil, tc.readErr
				case tc.live == "":
					return true, nil, apierrors.NewNotFound(a.GetResource().GroupResource(), name)
				}
				current := bravo.DeepCopy()
				current.SetUID(types.UID(tc.live))
				return true, current, nil
			})
			if list, err := servers.List(t.Context(), metav1.ListOptions{}); err != nil || len(list.Items) != 2 {
				t.Fatalf("both servers must be listed: %v", err)
			}

			got := readFleetAs[fleetResource](t, clusterTestRegistry(home), &auth.User{ID: 42, Role: "admin"}, pagedServerURL)
			want := 1
			if tc.partial {
				want = 2
			}
			if got.Partial != tc.partial || (len(got.Issues) != 0) != tc.partial || len(got.Items) != want || got.Items[0].Target.UID != "uid-alpha" {
				t.Fatalf("partial=%t issues=%+v rows=%d, want partial=%t and %d rows", got.Partial, got.Issues, len(got.Items), tc.partial, want)
			}
		})
	}
}
