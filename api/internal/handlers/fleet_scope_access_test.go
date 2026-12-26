package handlers

import (
	"encoding/json"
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

func TestDiscoveryRechecksAllScopesAfterFinalLookup(t *testing.T) {
	for _, tc := range []struct{ path, permission string }{
		{"/namespaces", "servers:read"},
		{"/fleet/placements?cluster=local", "servers:create"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			withAllowedNamespaces(t, []string{scope.DefaultNamespace, "other"})
			rt, u, k, _ := inlineTestPlacement(t, "servers:read", "servers:create", "templates:read")
			r := mountedFleet(rt)
			MountNamespaces(r, rt.Registry)

			// Measure the last lookup on a successful request so the test does
			// not depend on how many discovery reads each route performs.
			lookups, revokeAt := 0, 0
			changed := false
			k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if a.(clienttesting.GetAction).GetName() == "other" {
					lookups++
					if lookups == revokeAt {
						_, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", tc.permission)
						if err != nil {
							t.Error(err)
						}
						changed = true
					}
				}
				return false, nil, nil
			})

			rr := doWithUser(t, r, http.MethodGet, tc.path, nil, u)
			body := rr.Body.String()
			if rr.Code != http.StatusOK || lookups == 0 || !strings.Contains(body, scope.DefaultNamespace) ||
				!strings.Contains(body, "other") || tc.permission == "servers:create" && !strings.Contains(body, `"game"`) {
				t.Fatalf("before revocation: lookups=%d status=%d body=%s", lookups, rr.Code, body)
			}

			revokeAt, lookups = lookups, 0
			rr = doWithUser(t, r, http.MethodGet, tc.path, nil, u)
			body = rr.Body.String()
			if !changed || rr.Code != http.StatusOK || strings.Contains(body, scope.DefaultNamespace) ||
				strings.Contains(body, "other") || strings.Contains(body, "template-uid") || strings.Contains(body, `"game"`) {
				t.Fatalf("after revocation at lookup %d: changed=%t lookups=%d status=%d body=%s", revokeAt, changed, lookups, rr.Code, body)
			}
		})
	}
}

func TestFleetScopesRequireReadableCollectionOrLiveTarget(t *testing.T) {
	for _, tc := range []struct {
		kind         string
		grants       []string
		shown, empty bool
	}{
		{"servers", []string{"servers:inventory"}, true, false},
		{"servers", []string{"servers:read"}, true, true},
		{"servers", []string{"schedules:read"}, false, false},
		{"backups", []string{"backups:read"}, false, false},
		{"schedules", []string{"schedules:read"}, false, false},
		{"schedules", []string{"servers:read"}, false, false},
		{"schedules", []string{"servers:inventory", "schedules:read"}, true, true},
		{"restores", []string{"servers:read", "backups:read"}, true, true},
	} {
		t.Run(tc.kind+"/"+strings.Join(tc.grants, "-"), func(t *testing.T) {
			rt, u, k, gs := inlineTestPlacement(t, tc.grants...)
			r := mountedFleet(rt)
			const ns = scope.DefaultNamespace
			check := func(want bool) {
				t.Helper()
				rr := doWithUser(t, r, http.MethodGet, "/fleet/"+tc.kind+"?cluster=local&namespace="+ns, nil, u)
				var data fleetResult[fleetResource]
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &data) != nil || (len(data.Scopes) == 1) != want || !want && (len(data.Items) > 0 || len(data.Issues) != 0 || data.Partial) {
					t.Fatalf("response %d %s", rr.Code, rr.Body)
				}
			}
			check(tc.shown)
			if err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Delete(t.Context(), gs.GetName(), metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			check(tc.empty)
		})
	}
}

func TestFleetRechecksScopeDuringDiscovery(t *testing.T) {
	for _, mode := range []string{"permissions", "server", "client", "membership", "direct-membership", "node", "placement", "namespace"} {
		t.Run(mode, func(t *testing.T) {
			rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read", "cluster:nodes:read")
			r := mountedFleet(rt)
			path := "/fleet/servers?cluster=local&namespace=" + scope.DefaultNamespace
			changed := false
			change := func(permission string) {
				changed = true
				if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", permission); err != nil {
					t.Error(err)
				}
			}
			switch mode {
			case "node":
				path = "/fleet/inventory?cluster=local"
				k.Typed.(*kubefake.Clientset).PrependReactor("list", "nodes", func(clienttesting.Action) (bool, runtime.Object, error) {
					change("cluster:nodes:read")
					return true, &corev1.NodeList{Items: []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "private-node"}}}}, nil
				})
			case "membership", "direct-membership":
				if mode == "direct-membership" {
					path = strings.TrimPrefix(path, "/fleet")
				}
				second := gs.DeepCopy()
				second.SetName("second")
				second.SetUID("second-uid")
				if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Create(t.Context(), second, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				// Revoke after the batch's first policy snapshot, before handoff.
				lists := 0
				k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
					lists++
					return false, nil, nil
				})
				k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
					if lists == 2 && a.(clienttesting.GetAction).GetName() == gs.GetNamespace() && !changed {
						changed = true
						if err := blockContentAction(t.Context(), rt, u.ID, "server.view"); err != nil {
							t.Error(err)
						}
					}
					return false, nil, nil
				})
			default:
				resource := "gameservers"
				if mode == "placement" {
					path = "/fleet/placements?cluster=local&namespace=" + scope.DefaultNamespace
					resource = "gametemplates"
				}
				k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
					switch mode {
					case "permissions", "placement":
						change("servers:write")
					case "server":
						change("servers:read")
					case "client":
						changed = true
						rt.Registry.Set("local", fleetTestClient())
					case "namespace":
						changed = true
						k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
							if a.(clienttesting.GetAction).GetName() != scope.DefaultNamespace {
								return false, nil, nil
							}
							return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "replacement"}}, nil
						})
					}
					return false, nil, nil
				})
			}
			rr := doWithUser(t, r, http.MethodGet, path, nil, u)
			data := rr.Body.String()
			if rr.Code != 200 || !changed || strings.Contains(data, "private-node") {
				t.Fatalf("%d %s", rr.Code, data)
			}
			switch mode {
			case "permissions":
				if !strings.Contains(data, "server-uid") || strings.Contains(data, "servers:write") || strings.Contains(data, `"canWrite":true`) {
					t.Fatal(data)
				}
			case "membership", "direct-membership":
				if !strings.Contains(data, "second-uid") || strings.Contains(data, "server-uid") {
					t.Fatal(data)
				}
			default:
				if strings.Contains(data, "server-uid") || strings.Contains(data, `"cluster":"local"`) {
					t.Fatal(data)
				}
			}
		})
	}
}

func TestFleetHiddenAndMissingFiltersMatch(t *testing.T) {
	rt, u, _, _ := inlineTestPlacement(t, "servers:read")
	r := mountedFleet(rt)
	for _, kind := range []string{"inventory", "servers", "schedules", "placements"} {
		read := func(cluster string) string {
			t.Helper()
			rr := doWithUser(t, r, http.MethodGet, "/fleet/"+kind+"?cluster="+cluster, nil, u)
			if rr.Code != 200 {
				t.Fatalf("%d %s", rr.Code, rr.Body)
			}
			return rr.Body.String()
		}
		absent := read("unknown")
		if remote := read("remote"); remote != absent || strings.Contains(remote, "remote") {
			t.Fatalf("%s hidden=%s missing=%s", kind, remote, absent)
		}
	}
}

func TestFleetCachedRemoteCannotOutliveRegistration(t *testing.T) {
	for _, mode := range []string{"missing", "incomplete", "standalone", "replaced", "offline-replaced", "hidden"} {
		t.Run(mode, func(t *testing.T) {
			rt, u, home, _ := inlineTestPlacement(t)
			if mode != "hidden" {
				bindAccountActor(t, rt.Store, u, "admin")
			}
			remote, _ := rt.Registry.Get("remote")
			original := remote.Dynamic.(*dynamicfake.FakeDynamicClient)
			if mode == "offline-replaced" {
				remote.Dynamic = nil
			}
			if mode != "standalone" {
				if err := home.Clusters().Delete(t.Context(), "remote", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "replaced" || mode == "offline-replaced" {
				cr := newCluster("remote", nil, nil)
				cr.SetUID("replacement")
				if _, err := home.Clusters().Create(t.Context(), cr, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "incomplete" || mode == "standalone" {
				home.ClusterStore = testRegistrationPages{home.Clusters(), "truncated"}
			}
			r := mountedFleet(rt)
			for _, path := range []string{"servers", "placements", "inventory"} {
				read := func(query string) string {
					t.Helper()
					rec := doWithUser(t, r, http.MethodGet, "/fleet/"+path+query, nil, u)
					if rec.Code != 200 {
						t.Fatalf("fleet %s status=%d %s", path, rec.Code, rec.Body)
					}
					return rec.Body.String()
				}
				all := read("")
				direct := read("?cluster=remote")
				if mode == "standalone" {
					if !strings.Contains(all, `"cluster":"remote"`) || !strings.Contains(direct, `"cluster":"remote"`) ||
						!strings.Contains(all, `"partial":true`) {
						t.Fatalf("verified standalone registration missing from %s: %s %s", path, all, direct)
					}
				} else if strings.Contains(all, "remote") || direct != read("?cluster=unknown") {
					t.Fatalf("cached client distinguishable through %s: %s %s", path, all, direct)
				}
			}
			if actions := original.Actions(); mode != "standalone" && len(actions) > 0 {
				t.Fatalf("queried stale workload: %v", actions)
			}
		})
	}
}
