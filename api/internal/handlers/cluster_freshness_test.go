package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestInventoryRechecksExactSectionAfterSlowReads(t *testing.T) {
	for _, permission := range []string{"cluster:read", "cluster:nodes:read"} {
		for _, path := range []string{"/cluster", "/cluster/stats"} {
			for _, mode := range []string{"allowed", "revoked", "client", "partial"} {
				t.Run(permission+path+"/"+mode, func(t *testing.T) {
					rt, user, k, _ := inlineTestPlacement(t, permission)
					r := chi.NewRouter()
					r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
					MountCluster(r, rt.Registry, rt.Store, "1.2.3", false, "")
					calls := 0
					k.Typed.(*kubefake.Clientset).PrependReactor("list", "nodes", func(clienttesting.Action) (bool, runtime.Object, error) {
						calls++
						nodes := &corev1.NodeList{Items: []corev1.Node{*readyNode("private-node", true, "4", "8Gi")}}
						switch mode {
						case "revoked":
							if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", permission); err != nil {
								t.Fatal(err)
							}
						case "client":
							rt.Registry.Set("local", fleetTestClient())
						case "partial":
							more := int64(1)
							nodes.RemainingItemCount = &more
						}
						return true, nodes, nil
					})
					rec := doWithUser(t, r, http.MethodGet, path, nil, user)
					if calls != 1 || (rec.Code == 200) != (mode == "allowed") || strings.Contains(rec.Body.String(), "private-node") != (path == "/cluster" && mode == "allowed") {
						t.Fatalf("%d calls %d %s", calls, rec.Code, rec.Body)
					}
				})
			}
		}
	}
}

func TestInventoryRejectsIncompleteNodeAndStorageLists(t *testing.T) {
	for _, resource := range []string{"nodes", "persistentvolumes"} {
		for _, key := range []string{"cluster:read", "cluster:storage:read"} {
			t.Run(key+"/"+resource, func(t *testing.T) {
				rt, u, k, _ := inlineTestPlacement(t, key)
				k.Typed.(*kubefake.Clientset).PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
					meta := metav1.ListMeta{Continue: "other-results"}
					if resource == "nodes" {
						return true, &corev1.NodeList{ListMeta: meta}, nil
					}
					return true, &corev1.PersistentVolumeList{ListMeta: meta}, nil
				})
				rec := doWithUser(t, mountedFleet(rt), http.MethodGet, "/fleet/inventory?cluster=local", nil, u)
				if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"partial":true`) || !strings.Contains(rec.Body.String(), `"items":[]`) {
					t.Fatalf("%d %s", rec.Code, rec.Body)
				}
			})
		}
	}
}

func TestInventoryPodCountCachePinsClientAndRejectsPartialPages(t *testing.T) {
	h := clusterHandler{clusterID: "shared", podCounts: &podCountCache{entries: map[string]podCountEntry{}}}
	for _, mode := range []string{"first", "second", "cycle", "partial"} {
		k := fleetTestClient()
		h.k = k
		calls := 0
		k.Typed.(*kubefake.Clientset).PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
			calls++
			pods := &corev1.PodList{}
			pod := corev1.Pod{Spec: corev1.PodSpec{NodeName: "shared-node"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
			switch mode {
			case "cycle":
				if calls <= 4 {
					pods.Continue = []string{"a", "b"}[calls%2]
				}
			case "partial":
				more := int64(1)
				pods.RemainingItemCount = &more
			case "first":
				pods.Items = []corev1.Pod{pod, pod}
			case "second":
				pods.Items = []corev1.Pod{pod}
			}
			return true, pods, nil
		})
		counts := h.countNodePods(t.Context())
		if mode == "cycle" || mode == "partial" {
			if counts != nil || calls > 3 {
				t.Fatalf("%s %d calls %+v", mode, calls, counts)
			}
			continue
		}
		want := int64(1)
		if mode == "first" {
			want = 2
		}
		if counts["shared-node"] != want || h.countNodePods(t.Context())["shared-node"] != want || calls != 1 {
			t.Fatalf("%s %d calls %+v", mode, calls, counts)
		}
	}
}
