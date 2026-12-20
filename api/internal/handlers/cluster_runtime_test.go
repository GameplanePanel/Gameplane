package handlers

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestClusterHandlersRejectUnboundRequests(t *testing.T) {
	f := kubernetesRegistration(t)
	reg, store := f.runtime.Registry, f.runtime.Store
	actor := testAdminUser()
	actor.ID = f.actor
	for _, tc := range []struct {
		name string
		rt   *access.Runtime
	}{
		{"absent", nil},
		{"missing store", &access.Runtime{Registry: reg}},
		{"missing database", &access.Runtime{Registry: reg, Store: &db.Store{}}},
		{"different registry", &access.Runtime{Registry: bindingTestRegistry(), Store: store}},
		{"unbound", f.runtime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := chi.NewRouter()
			r.Use(testRuntimeSession(tc.rt, actor))
			MountClusterActions(r, f.local, true, "")
			MountClusters(r, reg, f.home, standaloneTestNamespace)
			MountCluster(r, reg, store, "test", true, "edge")
			MountNamespaces(r, reg)
			before := kubeClientCalls(t, f.local) + kubeClientCalls(t, f.home)
			if tc.rt != f.runtime {
				for _, path := range []string{"/namespaces", "/clusters", "/cluster", "/cluster/info", "/cluster/stats"} {
					if rec := inventoryRequest(t, r, actor, http.MethodGet, path); rec.Code != http.StatusForbidden {
						t.Fatalf("%s returned HTTP %d", path, rec.Code)
					}
				}
			}
			for _, op := range []struct{ method, path string }{
				{"POST", "/clusters"}, {"DELETE", "/clusters/remote"},
				{"PUT", "/clusters/remote/gateway"}, {"DELETE", "/clusters/remote/gateway"},
				{"PUT", "/clusters/remote/kubeconfig"}, {"POST", "/cluster/nodes:join"}, {"POST", "/cluster/kubeconfig"},
			} {
				rec := inventoryRequest(t, r, actor, op.method, op.path)
				if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Disposition") != "" {
					t.Fatalf("%s %s returned HTTP %d", op.method, op.path, rec.Code)
				}
			}
			if kubeClientCalls(t, f.local)+kubeClientCalls(t, f.home) != before {
				t.Fatal("unverified request reached the management or workload client")
			}
		})
	}
}

func TestNamespaceDiscoveryRechecksAfterOtherNamespaces(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace, "second"})
	for _, change := range []string{"none", "block", "logout", "replace", "transfer"} {
		t.Run(change, func(t *testing.T) {
			grants := []string{"servers:inventory"}
			if change == "transfer" {
				grants = nil
			}
			rt, u, k, gs := inlineTestPlacement(t, grants...)
			client := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			persist := func() {
				t.Helper()
				if err := client.Tracker().Update(kube.GVRs["servers"], gs.DeepCopy(), gs.GetNamespace()); err != nil {
					t.Fatal(err)
				}
			}
			if change == "transfer" {
				gs.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(u.ID, 10)})
				persist()
			}
			sessions := auth.NewSessionStore(rt.Store)
			sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
			token, _, err := sessions.Create(t.Context(), u.ID)
			if err != nil {
				t.Fatal(err)
			}
			r := chi.NewRouter()
			r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil))
			MountNamespaces(r, rt.Registry)
			scanned := false
			client.PrependReactor("list", "gameservers", func(a ktesting.Action) (bool, runtime.Object, error) {
				if a.GetNamespace() == "second" && !scanned {
					scanned = true
					switch change {
					case "replace":
						gs.SetUID("replacement")
						persist()
					case "transfer":
						gs.SetAnnotations(nil)
						persist()
					case "block":
						if err := blockContentAction(t.Context(), rt, u.ID, "server.view"); err != nil {
							t.Fatal(err)
						}
					case "logout":
						if err := sessions.DeleteForUser(t.Context(), u.ID); err != nil {
							t.Fatal(err)
						}
					}
				}
				return false, nil, nil
			})
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/namespaces", nil)
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			want := http.StatusOK
			if change == "logout" {
				want = http.StatusForbidden
			}
			if !scanned || rec.Code != want || strings.Contains(rec.Body.String(), scope.DefaultNamespace) != (change == "none") {
				t.Fatalf("scanned=%t status %d %s", scanned, rec.Code, rec.Body)
			}
		})
	}
}
