package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func catalogSession(t *testing.T, k *kube.Client, actor *auth.User) (*access.Runtime, http.Handler) {
	t.Helper()
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	r := chi.NewRouter()
	r.Use(fleetSession(t, rt, actor), rbac.MiddlewareWithServerAccess(rt, nil))
	MountModulesWithRegistry(r, rt.Registry, "gameplane-system")
	MountResources(r, rt.Registry, rt.Store)
	return rt, r
}

func TestCatalogRequiresBoundRuntimeBeforeLookup(t *testing.T) {
	reg := bindingTestRegistry()
	k := reg.Default()
	store := newTestStore(t)
	actor := workloadTestActor(t, store, "catalog-admin", "admin")
	for _, rt := range []*access.Runtime{nil, {Registry: reg}, {Registry: bindingTestRegistry(), Store: store}} {
		r := chi.NewRouter()
		r.Use(testRuntimeSession(rt, actor))
		MountModulesWithRegistry(r, reg, "gameplane-system")
		MountResources(r, reg, store)
		before := kubeClientCalls(t, k)
		for _, op := range []string{
			"GET /templates", "GET /templates/arena", "POST /templates", "PUT /templates/arena", "DELETE /templates/arena",
			"GET /modules/sources", "POST /modules/sources", "PUT /modules/sources/catalog", "DELETE /modules/sources/catalog",
			"GET /modules", "GET /modules/arena", "POST /modules", "PATCH /modules/arena", "DELETE /modules/arena",
			"GET /modules/catalog", "POST /modules/builder/export", "GET /modules/arena/locales/fr",
			"POST /modules/sources/catalog/upload", "DELETE /modules/sources/catalog/upload/arena",
		} {
			method, path, _ := strings.Cut(op, " ")
			if rr := doWithUser(t, r, method, path, nil, actor); rr.Code != http.StatusForbidden {
				t.Fatalf("unbound %s returned %d %s", op, rr.Code, rr.Body)
			}
		}
		if kubeClientCalls(t, k) != before {
			t.Fatal("queried a workload without the configured access runtime")
		}
	}
	r := chi.NewRouter()
	r.Use(testRuntimeSession(&access.Runtime{Registry: reg, Store: store}, actor))
	MountResources(r, reg, newTestStore(t))
	before := kubeClientCalls(t, k)
	if rr := doWithUser(t, r, http.MethodGet, "/templates", nil, actor); rr.Code != http.StatusForbidden || kubeClientCalls(t, k) != before {
		t.Fatalf("template lookup with the wrong policy store: %d %s", rr.Code, rr.Body)
	}
}

func TestCatalogRechecksCredentialAtHandoff(t *testing.T) {
	for _, tc := range []struct {
		method, path, verb, resource string
		body                         any
		status                       int
	}{
		{"GET", "/templates/game", "get", "gametemplates", nil, 200},
		{"GET", "/modules/sources", "list", "modulesources", nil, 200},
		{"POST", "/modules/sources", "list", "modulesources", map[string]any{
			"name": "linked", "type": "http", "http": map[string]any{"url": "https://example.org/game", "secretRef": map[string]any{"name": "fresh"}}}, 201},
		{"PATCH", "/modules/game", "get", "modules", upgradeRequest{Version: "2"}, 200},
		{"DELETE", "/modules/game", "list", "gameservers", nil, 204},
		{"DELETE", "/modules/sources/catalog", "list", "modules", nil, 204},
		{"DELETE", "/templates/game", "get", "gametemplates", nil, 204},
	} {
		for _, scenario := range []string{"unchanged", "logout", "suspended", "replaced-client"} {
			t.Run(tc.method+" "+tc.path+"/"+scenario, func(t *testing.T) {
				tmpl := templateObj("game", nil)
				testObjectIdentity(tmpl)
				tmpl.Object["spec"] = map[string]any{"image": "sensitive-image"}
				k := fakeKubeClient(tmpl, newSource("catalog", nil), newModule("game", map[string]any{"name": "game", "version": "1"}))
				actor := testAdminUser()
				rt, r := catalogSession(t, k, actor)
				dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
				observed := false
				dyn.PrependReactor(tc.verb, tc.resource, func(ktesting.Action) (bool, runtime.Object, error) {
					observed = true
					var err error
					switch scenario {
					case "logout":
						err = auth.NewSessionStore(rt.Store).DeleteForUser(t.Context(), actor.ID)
					case "suspended":
						_, err = rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", actor.ID)
					case "replaced-client":
						rt.Registry.Set(scope.DefaultCluster, fakeKubeClient())
					}
					if err != nil {
						t.Fatal(err)
					}
					return false, nil, nil
				})
				rr := doWithUser(t, r, tc.method, tc.path, tc.body, actor)
				want := tc.status
				if scenario != "unchanged" {
					want = http.StatusForbidden
					for _, a := range dyn.Actions() {
						if a.GetVerb() != "get" && a.GetVerb() != "list" {
							t.Fatalf("stale authority reached %s %s", a.GetVerb(), a.GetResource())
						}
					}
					if strings.Contains(rr.Body.String(), "sensitive-image") || strings.Contains(rr.Body.String(), "catalog") {
						t.Fatalf("exposed catalog data: %s", rr.Body)
					}
				}
				if !observed || rr.Code != want {
					t.Fatalf("observed=%t got %d want %d: %s", observed, rr.Code, want, rr.Body)
				}
			})
		}
	}
}

func TestModuleUpgradePinsTheStoredInstallation(t *testing.T) {
	for _, scenario := range []string{"missing-uid", "missing-version", "live"} {
		t.Run(scenario, func(t *testing.T) {
			mod := newModule("game", map[string]any{"name": "game", "version": "1"})
			if scenario == "missing-uid" {
				mod.SetUID("")
			} else if scenario == "missing-version" {
				mod.SetResourceVersion("")
			}
			k := fakeKubeClient(mod)
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			patched := false
			dyn.PrependReactor("patch", "modules", func(action ktesting.Action) (bool, runtime.Object, error) {
				patched = true
				var supplied unstructured.Unstructured
				if err := json.Unmarshal(action.(ktesting.PatchAction).GetPatch(), &supplied.Object); err != nil ||
					supplied.GetUID() != mod.GetUID() || supplied.GetResourceVersion() != mod.GetResourceVersion() {
					t.Fatalf("upgrade without exact identity: %+v (%v)", supplied.Object, err)
				}
				return false, nil, nil
			})
			rr := do(t, mountModulesRouter(t, k), http.MethodPatch, "/modules/game", upgradeRequest{Version: "2"})
			if scenario == "live" && (!patched || rr.Code != 200) || scenario != "live" && (patched || rr.Code != 409) {
				t.Fatalf("patched=%t status=%d %s", patched, rr.Code, rr.Body)
			}
		})
	}
}

func TestModuleUninstallConcealsBlockedServer(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		mod := newModule("game", map[string]any{"name": "game"})
		tmpl := templateObj("game", nil)
		testObjectIdentity(tmpl)
		gs := newServerObj(scope.DefaultNamespace, "arena")
		gs.SetUID("server-uid")
		testObjectIdentity(gs)
		_ = unstructured.SetNestedField(gs.Object, "game", "spec", "templateRef", "name")
		user := inventoryUser(scope.DefaultCluster, "*", "modules:read")
		user.Perms[scope.DefaultCluster]["*"]["servers:read"] = struct{}{}
		user.Perms[scope.DefaultCluster]["*"]["modules:uninstall"] = struct{}{}
		rt, r := catalogSession(t, fakeKubeClient(mod, gs, tmpl), user)
		if blocked {
			if err := blockContentAction(t.Context(), rt, user.ID, "server.view"); err != nil {
				t.Fatal(err)
			}
		}
		rr := doWithUser(t, r, http.MethodDelete, "/modules/game", nil, user)
		if rr.Code != 409 || strings.Contains(rr.Body.String(), "arena") == blocked {
			t.Fatalf("blocked=%t got %d %s", blocked, rr.Code, rr.Body)
		}
	}
}

func TestTemplateChangesCheckCustomVersionEnvironment(t *testing.T) {
	for _, scenario := range []string{"valid", "malformed", "rcon", "password", "modpack", "create", "display-only"} {
		t.Run(scenario, func(t *testing.T) {
			tmpl := templateObj("game", nil)
			testObjectIdentity(tmpl)
			tmpl.Object["spec"] = map[string]any{"image": "game:latest", "customVersion": customRule()}
			if scenario == "display-only" {
				_ = unstructured.SetNestedField(tmpl.Object, "VERSION", "spec", "rcon", "passwordEnv")
			}
			k := fakeKubeClient(tmpl)
			admin := testAdminUser()
			_, router := catalogSession(t, k, admin)
			target := tmpl.DeepCopy()
			method, path, want := http.MethodPut, "/templates/game", http.StatusForbidden
			spec := target.Object["spec"].(map[string]any)
			switch scenario {
			case "valid":
				spec["image"] = "game:next"
				want = http.StatusOK
			case "display-only":
				spec["displayName"] = "Same workload"
				want = http.StatusOK
			case "malformed":
				spec["customVersion"].(map[string]any)["pattern"] = "["
			case "rcon", "create":
				spec["rcon"] = map[string]any{"passwordEnv": "VERSION"}
				if scenario == "create" {
					method, path = http.MethodPost, "/templates"
					target.SetName("new")
					target.SetUID("")
					target.SetResourceVersion("")
				}
			case "password":
				spec["configSchema"] = []any{map[string]any{"name": "private", "type": "password", "envName": "VERSION"}}
			case "modpack":
				providers := []any{map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "VERSION"}}}
				_ = unstructured.SetNestedSlice(spec, providers, "capabilities", "mods", "registry", "providers")
			}
			rr := doWithUser(t, router, method, path, target, admin)
			if rr.Code != want {
				t.Fatalf("got %d want %d %s", rr.Code, want, rr.Body)
			}
			if want == http.StatusForbidden {
				for _, a := range k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
					if a.GetVerb() == "create" || a.GetVerb() == "update" {
						t.Fatal("unsafe version environment reached Kubernetes")
					}
				}
			}
		})
	}
}
