package handlers

import (
	"net/http"
	"strconv"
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

func TestPersonalServersRecheckOwnerAfterNamespaceFanout(t *testing.T) {
	const ns = scope.DefaultNamespace
	for _, change := range []string{"transferred", "recreated"} {
		t.Run(change, func(t *testing.T) {
			withAllowedNamespaces(t, []string{ns, "other"})
			rt, u, k, gs := inlineTestPlacement(t)
			gs.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(u.ID, 10)})
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			r := mountedFleet(rt)
			MountOwnership(r, rt.Registry, rt.Store)

			changed := gs.DeepCopy()
			if change == "transferred" {
				changed.SetAnnotations(nil)
			} else {
				changed.SetUID("replacement")
			}
			// The first namespace's owner grant expires while the second is listed.
			later, sawLateRead := false, false
			fake := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			fake.PrependReactor("list", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if a.GetNamespace() == "other" {
					later = true
				}
				return false, nil, nil
			})
			fake.PrependReactor("get", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if later && a.GetNamespace() == ns {
					sawLateRead = true
					return true, changed, nil
				}
				return false, nil, nil
			})

			for _, selector := range []string{ns, "", "%20"} {
				rr := doWithUser(t, r, http.MethodGet, "/users/me/servers?namespace="+selector, nil, u)
				if rr.Code != http.StatusOK || strings.Count(rr.Body.String(), "server-uid") != 1 || later {
					t.Fatalf("selected namespace %q: status=%d later=%t body=%s", selector, rr.Code, later, rr.Body)
				}
			}
			rr := doWithUser(t, r, http.MethodGet, "/users/me/servers", nil, u)
			body := rr.Body.String()
			if rr.Code != http.StatusOK || !sawLateRead || strings.Contains(body, "arena") ||
				strings.Contains(body, "server-uid") || strings.Contains(body, "replacement") {
				t.Fatalf("after namespace fanout: status=%d late read=%t body=%s", rr.Code, sawLateRead, body)
			}
		})
	}
}

func TestPersonalServersRecheckPolicyAfterLastNamespaceLookup(t *testing.T) {
	for _, change := range []string{"session", "block"} {
		t.Run(change, func(t *testing.T) {
			withAllowedNamespaces(t, []string{scope.DefaultNamespace, "other"})
			rt, u, k, _ := inlineTestPlacement(t, "servers:read")
			r := mountedFleet(rt)
			MountOwnership(r, rt.Registry, rt.Store)
			rr := doWithUser(t, r, http.MethodGet, "/users/me/servers", nil, u)
			if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "server-uid") {
				t.Fatalf("before revocation: status=%d body=%s", rr.Code, rr.Body)
			}

			// Revoke access to the first namespace's server while verifying the
			// final namespace, after both lists have already been collected.
			listed, changed := false, false
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if a.GetNamespace() == "other" {
					listed = true
				}
				return false, nil, nil
			})
			k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if listed && a.(clienttesting.GetAction).GetName() == "other" && !changed {
					changed = true
					var err error
					if change == "session" {
						_, err = rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", u.ID)
					} else {
						err = blockContentAction(t.Context(), rt, u.ID, "server.view")
					}
					if err != nil {
						t.Error(err)
					}
				}
				return false, nil, nil
			})

			rr = doWithUser(t, r, http.MethodGet, "/users/me/servers", nil, u)
			body := rr.Body.String()
			if !changed || rr.Code != http.StatusOK || strings.Contains(body, "arena") || strings.Contains(body, "server-uid") {
				t.Fatalf("after last namespace lookup: changed=%t status=%d body=%s", changed, rr.Code, body)
			}
		})
	}
}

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
