package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestFleetRejectsUnverifiedRuntimeBeforeDiscovery(t *testing.T) {
	reg := bindingTestRegistry()
	rt := &access.Runtime{Registry: reg, Store: newTestStore(t)}
	admin := workloadTestActor(t, rt.Store, "fleet-administrator", "admin")
	suspended := workloadTestActor(t, rt.Store, "former-administrator", "admin")
	if _, err := rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", suspended.ID); err != nil {
		t.Fatal(err)
	}
	home := reg.Default()
	remote, _ := reg.Get("remote")
	for _, tc := range []struct {
		name    string
		runtime *access.Runtime
		actor   *auth.User
	}{
		{"absent", nil, admin},
		{"missing-registry", &access.Runtime{Store: rt.Store}, admin},
		{"missing-store", &access.Runtime{Registry: reg}, admin},
		{"missing-database", &access.Runtime{Registry: reg, Store: &db.Store{}}, admin},
		{"wrong-registry", &access.Runtime{Registry: bindingTestRegistry(), Store: rt.Store}, admin},
		{"wrong-store", &access.Runtime{Registry: reg, Store: newTestStore(t)}, admin},
		{"invalid-user", rt, &auth.User{}},
		{"suspended", rt, suspended},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := chi.NewRouter()
			r.Use(testRuntimeSession(tc.runtime, tc.actor))
			MountFleet(r, reg, rt.Store)
			MountOwnership(r, reg, rt.Store)
			before := kubeClientCalls(t, home) + kubeClientCalls(t, remote)
			for _, path := range []string{"/fleet/servers", "/fleet/backups", "/fleet/restores", "/fleet/schedules",
				"/fleet/placements", "/fleet/inventory", "/servers/arena/access", "/users/me/servers", "/servers/arena/access/transfer-options"} {
				resp := inventoryRequest(t, r, tc.actor, http.MethodGet, path)
				if resp.Code != http.StatusForbidden {
					t.Fatalf("%s returned %d %s", path, resp.Code, resp.Body)
				}
			}
			for method, path := range map[string]string{http.MethodPost: "/servers/arena:transfer", http.MethodPut: "/servers/arena:collaborators"} {
				if resp := inventoryRequest(t, r, tc.actor, method, path); resp.Code != http.StatusForbidden {
					t.Fatalf("%s returned %d %s", path, resp.Code, resp.Body)
				}
			}
			if kubeClientCalls(t, home)+kubeClientCalls(t, remote) != before {
				t.Fatal("unverified fleet request reached Kubernetes")
			}
		})
	}
}

func TestFleetAccessRequiresBindingForExactCallerAndTarget(t *testing.T) {
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	other := workloadTestActor(t, rt.Store, "other-fleet-user", "admin")
	ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), user)
	var b access.Binding
	check := rbac.MiddlewareWithServerAccess(rt, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ = access.ServerFrom(r.Context())
	}))
	check.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/arena/access", nil))
	if b.Revalidate == nil || !b.Revalidate(ctx, user.ID) {
		t.Fatal("missing live authorized control")
	}
	sibling := fleetObject("GameServer", gs.GetNamespace(), "sibling", "sibling-id")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Create(ctx, sibling, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	MountFleet(r, rt.Registry, rt.Store)
	for _, tc := range []struct {
		name, path string
		caller     *auth.User
		attach     bool
	}{
		{"unbound", "arena", user, false},
		{"unbound-admin", "arena", other, false},
		{"missing-recheck", "arena", user, true},
		{"sibling", "sibling", user, true},
		{"other-user", "arena", other, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqCtx := access.WithRuntime(t.Context(), rt)
			if tc.attach {
				binding := b
				if tc.name == "missing-recheck" {
					binding.Revalidate = nil
				}
				reqCtx = access.WithBinding(reqCtx, binding)
			}
			before := kubeClientCalls(t, k)
			req := httptest.NewRequestWithContext(auth.WithUser(reqCtx, tc.caller), http.MethodGet, "/servers/"+tc.path+"/access", nil)
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, req)
			if resp.Code != http.StatusNotFound || kubeClientCalls(t, k) != before {
				t.Fatalf("invalid access binding reached the server: %d %s", resp.Code, resp.Body)
			}
		})
	}
}
