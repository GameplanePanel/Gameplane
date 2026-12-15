package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestPersonalServersPinNamespaceBeforeListingAndRecheckAfterFanout(t *testing.T) {
	const ns = scope.DefaultNamespace
	for _, mode := range []string{"visible", "replaced", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			withAllowedNamespaces(t, []string{ns, "other"})
			rt, u, k, gs := inlineTestPlacement(t, "servers:read")
			// An allowlist may repeat a name. The cluster itself holds just one Namespace.
			withAllowedNamespaces(t, []string{ns, "other", ns})
			r := mountedFleet(rt)
			MountOwnership(r, rt.Registry, rt.Store)
			other := gs.DeepCopy()
			other.SetNamespace("other")
			other.SetUID("other-uid")
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace("other").Create(t.Context(), other, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			reads := 0
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				reads++
				switch {
				case mode == "replaced" && a.GetNamespace() == ns:
					k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
						if a.(clienttesting.GetAction).GetName() != ns {
							return false, nil, nil
						}
						return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "replacement"}}, nil
					})
				case mode == "revoked" && a.GetNamespace() == "other":
					if err := blockContentAction(t.Context(), rt, u.ID, "server.view"); err != nil {
						t.Fatal(err)
					}
				}
				return false, nil, nil
			})
			rr := doWithUser(t, r, http.MethodGet, "/users/me/servers", nil, u)
			body := rr.Body.String()
			if rr.Code != 200 || reads != 2 || strings.Count(body, "other-uid") != 1 || strings.Count(body, "server-uid") != map[bool]int{true: 1}[mode == "visible"] {
				t.Fatalf("reads %d status %d %s", reads, rr.Code, rr.Body)
			}
		})
	}
}
