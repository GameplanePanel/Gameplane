package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const recoveryDispatchBody = `{"requests":[{"action":"backups.view","operation":{"transport":"HTTP","name":"GET /backups/{name}"},"resource":{"name":"nightly","uid":"backup-uid"}}]}`

func TestActivityAndRecoveryRequireTheOriginalBinding(t *testing.T) {
	rt, _, k, _ := inlineTestPlacement(t, "servers:read")
	prepareRepository(t, k, "approved")
	admin := workloadTestActor(t, rt.Store, "activity-admin", "admin")
	other := workloadTestActor(t, rt.Store, "other-admin", "admin")
	otherReg := bindingTestRegistry()
	lookups := 0
	record := func(ktesting.Action) (bool, runtime.Object, error) {
		lookups++
		return false, nil, nil
	}
	k.Typed.(*kubefake.Clientset).PrependReactor("list", "secrets", record)
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "backups", record)
	for _, scenario := range []string{"original", "missing-binding", "missing-runtime", "missing-registry", "missing-database", "other-registry", "other-actor", "different-uid", "different-policy", "lost-callback"} {
		t.Run(scenario, func(t *testing.T) {
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			// Change the admitted request before the final route, including
			// cases in which both accounts are primary administrators.
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					ctx := req.Context()
					b, ok := access.ServerFrom(ctx)
					if !ok {
						t.Fatal("route did not receive its initial binding")
					}
					switch scenario {
					case "missing-binding":
						b = access.Binding{}
					case "missing-runtime":
						ctx = access.WithRuntime(ctx, nil)
					case "missing-registry":
						ctx = access.WithRuntime(ctx, &access.Runtime{Store: rt.Store})
					case "missing-database":
						ctx = access.WithRuntime(ctx, &access.Runtime{Registry: rt.Registry, Store: &db.Store{}})
					case "other-registry":
						ctx = access.WithRuntime(ctx, &access.Runtime{Registry: otherReg, Store: rt.Store})
					case "other-actor":
						ctx = auth.WithUser(ctx, other)
					case "different-uid":
						b.Server.Target.UID = "replacement"
					case "different-policy":
						b.Snapshot.Target.NamespaceUID = "replacement"
					case "lost-callback":
						b.Revalidate = nil
					}
					next.ServeHTTP(w, req.WithContext(access.WithBinding(ctx, b)))
				})
			})
			MountServerSettings(r, rt.Registry, nil)
			want := http.StatusNotFound
			if scenario == "original" {
				want = http.StatusOK
			}
			lookups = 0
			for _, route := range []struct {
				method, path string
				body         any
			}{
				{"GET", "/servers/arena/activity", nil},
				{"GET", "/servers/arena/access/recovery-options?expectedUid=server-uid", nil},
				{"POST", "/servers/arena/access/preview", json.RawMessage(recoveryDispatchBody)},
			} {
				rec := doWithUser(t, r, route.method, route.path, route.body, admin)
				if rec.Code != want {
					t.Fatalf("%s returned %d, want %d: %s", route.path, rec.Code, want, rec.Body)
				}
			}
			if scenario == "original" && lookups < 2 || scenario != "original" && lookups != 0 {
				t.Fatalf("unexpected protected lookups: %d", lookups)
			}
		})
	}
}

func TestPreviewRechecksAuthorityAtBodyAndChildBoundaries(t *testing.T) {
	for _, when := range []string{"role-during-body", "client-during-body", "role-during-child"} {
		t.Run(when, func(t *testing.T) {
			rt, u, k, _ := inlineTestPlacement(t, "servers:read", "backups:read")
			replacement, _ := bindingTestRegistry().Get(scope.DefaultCluster)
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountServerSettings(r, rt.Registry, nil)
			ctx := auth.WithUser(t.Context(), u)
			revoke := func() {
				t.Helper()
				if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='backups:read'"); err != nil {
					t.Fatal(err)
				}
			}
			reads := 0
			for _, client := range []*kube.Client{k, replacement} {
				client.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "backups", func(ktesting.Action) (bool, runtime.Object, error) {
					reads++
					if when == "role-during-child" {
						revoke()
					}
					return false, nil, nil
				})
			}
			body := &ownerRequestReader{reader: strings.NewReader(recoveryDispatchBody), before: func() {
				switch when {
				case "role-during-body":
					revoke()
				case "client-during-body":
					rt.Registry.Set(scope.DefaultCluster, replacement)
				}
			}}
			req := httptest.NewRequestWithContext(ctx, "POST", "/servers/arena/access/preview", body)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			want := 0
			if when == "role-during-child" {
				want = 1
			}
			if body.before != nil || reads != want || rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "backups.view") {
				t.Fatalf("stale preview: %d child reads, status %d: %s", reads, rec.Code, rec.Body)
			}
		})
	}
}
