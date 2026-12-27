package handlers

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestServerResourcesRequireCurrentCallerClientAndBinding(t *testing.T) {
	for _, change := range []string{"other-user", "unbound", "missing-reload", "missing-validation", "foreign-object", "foreign-policy", "client-replaced", "foreign-result", "revoked"} {
		t.Run(change, func(t *testing.T) {
			gs := serverWithConfig("alpha", plainConfig())
			testObjectIdentity(gs)
			k := fakeKubeClient(gs, redactTemplate())
			rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
			actor := workloadTestActor(t, rt.Store, "server-admin", "admin")
			other := workloadTestActor(t, rt.Store, "different-admin", "admin")
			foreign := fakeKubeClient(gs.DeepCopy(), redactTemplate())
			seedWorkloadNamespaces(t, foreign, scope.DefaultCluster)
			r := chi.NewRouter()
			r.Use(testRuntimeSession(rt, actor), rbac.MiddlewareWithServerAccess(rt, nil))
			var calls int
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					ctx := req.Context()
					b, ok := access.ServerFrom(ctx)
					if !ok {
						t.Fatal("missing initial server authorization")
					}
					calls++
					switch change {
					case "other-user":
						ctx = auth.WithUser(ctx, other)
					case "unbound":
						b = access.Binding{}
					case "missing-reload":
						b.ReadCurrent = nil
					case "missing-validation":
						b.Revalidate = nil
					case "foreign-object":
						b.Server.Object = gs.DeepCopy()
						b.Server.Object.SetUID("replacement")
					case "foreign-policy":
						b.Snapshot.Target.UID = "other-server"
					case "client-replaced":
						rt.Registry.Set(scope.DefaultCluster, foreign)
						defer rt.Registry.Set(scope.DefaultCluster, k)
					case "foreign-result":
						reload := b.ReadCurrent
						b.ReadCurrent = func(check context.Context) (access.Binding, bool) {
							live, valid := reload(check)
							live.Server.Object = gs.DeepCopy()
							live.Server.Object.SetUID("foreign-result")
							return live, valid
						}
					case "revoked":
						changeEpoch := func(check context.Context, epoch int) {
							if _, err := rt.Store.DB.ExecContext(check, "UPDATE users SET session_epoch=? WHERE id=?", epoch, actor.ID); err != nil {
								t.Fatal(err)
							}
						}
						changeEpoch(ctx, 1)
						defer changeEpoch(ctx, 0)
					}
					next.ServeHTTP(w, req.WithContext(access.WithBinding(ctx, b)))
				})
			})
			MountResources(r, rt.Registry, rt.Store)
			MountTunnelCredentials(r, rt.Registry)
			for _, route := range []string{"GET /servers/alpha", "GET /servers/alpha/template", "PUT /servers/alpha", "DELETE /servers/alpha",
				"GET /servers/alpha:tunnel-credentials", "PUT /servers/alpha:tunnel-credentials", "DELETE /servers/alpha:tunnel-credentials"} {
				method, path, _ := strings.Cut(route, " ")
				before := calls
				rec := do(t, r, method, path, gs)
				if calls != before+1 || rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound ||
					strings.Contains(rec.Body.String(), "configSchema") || strings.Contains(rec.Body.String(), "hello") {
					t.Fatalf("%s: %d %s", route, rec.Code, rec.Body)
				}
				assertNoSecretLeak(t, rec.Body.String())
			}
			for _, client := range []*kube.Client{k, foreign} {
				for _, a := range client.Typed.(*kubefake.Clientset).Actions() {
					if a.GetResource().Resource == "secrets" {
						t.Fatalf("invalid binding accessed a Secret through %s", a.GetVerb())
					}
				}
				for _, a := range client.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
					if a.GetVerb() != "get" {
						t.Fatalf("invalid binding performed %s", a.GetVerb())
					}
				}
			}
		})
	}
}

func TestServerWriteRechecksCredentialBeforeProjection(t *testing.T) {
	for _, op := range []string{"create", "clone", "update"} {
		t.Run(op, func(t *testing.T) {
			server := serverWithConfig("alpha", plainConfig())
			k := fakeKubeClient(redactTemplate())
			method, verb, path, status := http.MethodPost, "create", "/servers", http.StatusCreated
			var body any = server
			name := server.GetName()
			if op != "create" {
				testObjectIdentity(server)
				k = fakeKubeClient(redactTemplate(), server)
				if op == "clone" {
					path, name, status = "/servers/alpha:clone", "beta", http.StatusOK
					body = map[string]any{"newName": name}
				} else {
					method, verb, path, status = http.MethodPut, "update", "/servers/alpha", http.StatusForbidden
				}
			}
			rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
			actor := workloadTestActor(t, rt.Store, "server-admin", "admin")
			called := false
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor(verb, "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				called = true
				_, err := rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID)
				return err != nil, nil, err
			})
			rec := do(t, authenticatedWorkloadRoutes(rt, actor), method, path, body)
			if !called || rec.Code != status || strings.Contains(rec.Body.String(), "hello") || strings.Contains(rec.Body.String(), "config") {
				t.Fatalf("returned server fields after session invalidation: %d %s", rec.Code, rec.Body)
			}
			assertNoSecretLeak(t, rec.Body.String())
			if method == http.MethodPost && rec.Body.Len() != 0 {
				t.Fatalf("expected empty success after session invalidation: %s", rec.Body)
			}
			if _, err := k.GetServer(t.Context(), scope.DefaultNamespace, name); err != nil {
				t.Fatalf("expected a committed server: %v", err)
			}
		})
	}
}

func TestGameServerRejectsForeignMetadataAndVersion(t *testing.T) {
	gs := newServerObj(scope.DefaultNamespace, "alpha")
	testObjectIdentity(gs)
	k := fakeKubeClient(gs, redactTemplate())
	router := adminWorkloadRoutes(t, k)
	for _, field := range []string{"name", "namespace", "uid", "resourceVersion"} {
		body := gs.DeepCopy()
		body.Object["metadata"].(map[string]any)[field] = "other"
		code := http.StatusForbidden
		if field == "resourceVersion" {
			code = http.StatusConflict
		}
		if rr := do(t, router, http.MethodPut, "/servers/alpha", body); rr.Code != code {
			t.Fatalf("foreign %s: %d %s", field, rr.Code, rr.Body)
		}
	}
	if rr := do(t, router, http.MethodPost, "/servers", newServerObj("other", "new-server")); rr.Code != http.StatusForbidden {
		t.Fatalf("created in conflicting namespace: %d %s", rr.Code, rr.Body)
	}
	for _, action := range k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
		if action.GetVerb() == "create" || action.GetVerb() == "update" {
			t.Fatal("sent a mismatched server to Kubernetes")
		}
	}
}
