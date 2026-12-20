package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestFleetPlacementShowsOnlyCurrentSelectedControls(t *testing.T) {
	for _, mode := range []string{"limited", "full", "none", "changed", "client"} {
		t.Run(mode, func(t *testing.T) {
			grants := []string{"servers:create", "templates:use"}
			if mode != "limited" {
				grants = append(grants, "templates:read")
			}
			if mode != "none" {
				grants = append(grants, "servers:security")
			}
			rt, u, k, _ := inlineTestPlacement(t, grants...)
			for key, uid := range map[string]string{"templates:use": "template-uid", "servers:security": "fsGroup"} {
				if key == "servers:security" && mode == "none" {
					continue
				}
				if _, err := rt.Store.DB.ExecContext(t.Context(), "INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES ('inline-manager',?,?)", key, uid); err != nil {
					t.Fatal(err)
				}
			}
			tmpl := fleetObject("GameTemplate", "", "game", "template-uid")
			tmpl.SetAnnotations(map[string]string{lastAppliedManifest: "private-manifest"})
			tmpl.Object["spec"] = map[string]any{"image": "raw-image", "configSchema": []any{
				map[string]any{"name": "LAUNCH", "envName": "MODS", "contentControl": "spoofed", "type": "string"},
				map[string]any{"name": "PASSWORD", "type": "password", "default": "private-value", "placeholder": "private-hint"},
			}, "capabilities": map[string]any{"mods": map[string]any{"idList": map[string]any{"env": "MODS"}}}}
			if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			stopped := false
			if mode == "changed" || mode == "client" {
				k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gametemplates", func(clienttesting.Action) (bool, runtime.Object, error) {
					if mode == "client" {
						rt.Registry.Set("local", fleetTestClient())
					} else if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='servers:create'"); err != nil {
						t.Error(err)
					}
					stopped = true
					return false, nil, nil
				})
			}
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountFleet(r, rt.Registry, rt.Store)
			rec := doWithUser(t, r, http.MethodGet, "/fleet/placements?cluster=local&namespace="+scope.DefaultNamespace, nil, u)
			var out fleetResult[fleetPlacement]
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
				t.Fatalf("placement status %d %s", rec.Code, rec.Body)
			}
			if mode == "changed" || mode == "client" {
				if !stopped || len(out.Items) != 0 || strings.Contains(rec.Body.String(), "raw-image") {
					t.Fatalf("stale placement %s", rec.Body)
				}
				return
			}
			limited := mode == "limited"
			if strings.Contains(rec.Body.String(), "private-") || !limited && !strings.Contains(rec.Body.String(), configRedactedMarker) {
				t.Fatalf("placement failed to preserve redaction %s", rec.Body)
			}
			if len(out.Items) != 1 || !strings.Contains(rec.Body.String(), "templatesLimited") || out.Items[0].TemplatesLimited != limited ||
				strings.Contains(rec.Body.String(), "spoofed") || strings.Contains(rec.Body.String(), "raw-image") == limited ||
				strings.Contains(rec.Body.String(), `"contentControl":"mods"`) != limited {
				t.Fatalf("unexpected catalog %s", rec.Body)
			}
			want := []string{"fsGroup"}
			if mode == "none" {
				want = []string{}
			}
			if got := out.Items[0].SecurityFields; got == nil || !slices.Equal(got, want) {
				t.Fatalf("wrong security field selection %s", rec.Body)
			}
			live, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(t.Context(), "game", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			rows, _, _ := unstructured.NestedSlice(live.Object, "spec", "configSchema")
			if rows[0].(map[string]any)["contentControl"] != "spoofed" {
				t.Fatal("projection changed installed template")
			}
		})
	}
}

type malformedFleetRegistration struct {
	kube.ClusterStore
	result *unstructured.Unstructured
}

func (s malformedFleetRegistration) Get(context.Context, string, metav1.GetOptions, ...string) (*unstructured.Unstructured, error) {
	return s.result, nil
}

func TestFleetCandidatePagesRequireConsistentDiscovery(t *testing.T) {
	for _, scenario := range []string{"complete", "truncated", "changed", "cycle", "duplicate", "missing-page"} {
		t.Run(scenario, func(t *testing.T) {
			home := fakeKubeClientWithClusters()
			home.ClusterStore = testRegistrationPages{home.Clusters(), scenario}
			h := fleetHandler{reg: clusterTestRegistry(home)}
			found, issues := h.candidates(t.Context(), "")
			if scenario == "complete" {
				if len(issues) != 0 || len(found) != 3 || found[0].id != "alpha" || found[1].id != "beta" || found[2].id != "local" {
					t.Fatalf("complete registration walk omitted a candidate: %+v %+v", found, issues)
				}
				return
			}
			if len(found) != 1 || found[0].id != "local" || len(issues) != 1 ||
				issues[0].Code != "unavailable" || issues[0].Cluster != "" || strings.Contains(issues[0].Message, "alpha") {
				t.Fatalf("inconsistent registration pages leaked partial data: %+v %+v", found, issues)
			}
		})
	}
	wrongNS := newCluster("alpha", nil, nil)
	wrongNS.SetNamespace("other")
	for _, response := range []*unstructured.Unstructured{nil, newCluster("other", nil, nil), wrongNS} {
		home := fakeKubeClientWithClusters()
		home.ClusterStore = malformedFleetRegistration{home.Clusters(), response}
		h := fleetHandler{reg: clusterTestRegistry(home)}
		h.reg.Set("alpha", fleetTestClient())
		if found, issues := h.candidates(t.Context(), "alpha"); len(found) != 0 || len(issues) != 1 || issues[0].Cluster != "" {
			t.Fatalf("malformed lookup accepted: %+v %+v", found, issues)
		}
	}
}

func TestFleetPaginationRejectsCyclesAndMalformedFilters(t *testing.T) {
	for _, kind := range []string{"servers", "placements"} {
		t.Run(kind, func(t *testing.T) {
			k := fleetTestClient()
			resource := "gameservers"
			if kind == "placements" {
				resource = "gametemplates"
			}
			calls := 0
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				calls++
				list := &unstructured.UnstructuredList{}
				if calls <= 4 {
					list.SetContinue([]string{"a", "b"}[(calls-1)%2])
				}
				return true, list, nil
			})
			u := inventoryUser("local", "*", "servers:read")
			u.Perms["local"]["*"]["servers:write"] = struct{}{}
			u.Perms["local"]["*"]["templates:read"] = struct{}{}
			r := fleetRouter(t, clusterTestRegistry(k), u)
			base := "/fleet/" + kind
			for _, query := range []string{"cluster=local;namespace=other", "limit=1;limit=2", "cluster=%zz"} {
				rr := inventoryRequest(t, r, u, "GET", base+"?"+query)
				if rr.Code != 400 || calls != 0 {
					t.Fatalf("malformed filter %s: %d, %d calls", query, rr.Code, calls)
				}
			}
			rr := inventoryRequest(t, r, u, "GET", base+"?cluster=local&namespace="+scope.DefaultNamespace)
			if rr.Code != 200 || calls != 3 || !strings.Contains(rr.Body.String(), `"partial":true`) {
				t.Fatalf("%d calls %s", calls, rr.Body)
			}
		})
	}
}
