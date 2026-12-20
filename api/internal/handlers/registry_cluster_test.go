package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Both clusters deliberately contain identical names but different identities,
// templates and saved values. A home-client fallback cannot pass these checks.
func modClusterFixture(cluster string) *kube.Client {
	tmpl := newTemplateObj("same-template", map[string]any{
		"provider": "modrinth", "community": cluster,
		"modpacks": map[string]any{"refEnv": cluster + "_PACK"},
	}, []any{
		map[string]any{"id": "default", "loader": "paper", "gameVersion": "default", "default": true},
		map[string]any{"id": "selected", "loader": cluster + "-loader", "gameVersion": cluster + "-version"},
	})
	tmpl.SetUID(types.UID(cluster + "-template"))
	tmpl.SetResourceVersion("1")
	_ = unstructured.SetNestedMap(tmpl.Object, map[string]any{"env": "MOD_IDS", "mode": "replace"}, "spec", "capabilities", "mods", "idList")
	gs := serverWithVersion(scope.DefaultNamespace, "alpha", "same-template", "selected")
	gs.SetUID(types.UID(cluster + "-uid"))
	gs.SetResourceVersion("17")
	gs.SetAnnotations(map[string]string{"gameplane.local/owner-id": "42", "gameplane.local/collaborators": "43"})
	setEnvVars(gs, []envKV{{Name: "KEEP", Value: cluster}})
	writeModIDs(gs, []ModID{{ID: cluster + "-saved", Name: cluster}})
	return fakeKubeClient(tmpl, gs)
}

func modClusterClients(home, remote *kube.Client) *kube.Registry {
	clients := kube.NewRegistry(scope.DefaultCluster)
	clients.Set(scope.DefaultCluster, home)
	clients.Set("remote", remote)
	return clients
}

func modRouteUser(cluster string, permissions ...string) *auth.User {
	perms := map[string]struct{}{}
	for _, permission := range permissions {
		perms[permission] = struct{}{}
	}
	return &auth.User{ID: 99, Perms: map[string]map[string]map[string]struct{}{
		cluster: {scope.DefaultNamespace: perms},
	}}
}

func clusterContentRouter(t *testing.T, clients *kube.Registry, user *auth.User, afterAuth func()) *chi.Mux {
	t.Helper()
	rt := fleetTestRuntime(t, clients)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), user)))
		})
	})
	r.Use(fleetSession(t, rt, user), rbac.MiddlewareWithServerAccess(rt, nil))
	if afterAuth != nil {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				afterAuth()
				next.ServeHTTP(w, req)
			})
		})
	}
	return r
}

func mountClusterModRouter(t *testing.T, clients *kube.Registry, set registrySet, user *auth.User, afterAuth func()) http.Handler {
	t.Helper()
	r := clusterContentRouter(t, clients, user, afterAuth)
	MountRegistryWithRegistry(r, clients, set)
	MountModIDsWithRegistry(r, clients)
	return r
}

type recordingRegistrySet struct {
	provider registry.Provider
	config   registry.Config
	calls    int
}

func (s *recordingRegistrySet) For(_ context.Context, cfg registry.Config) (registry.Provider, bool) {
	s.calls++
	s.config = cfg
	return s.provider, true
}

func (s *recordingRegistrySet) Available(context.Context, string) bool {
	s.calls++
	return true
}

func remoteVersionProvider() *versionsProvider {
	return &versionsProvider{versions: []registry.Version{{ID: "remote-pack", Loaders: []string{"remote-loader"}, GameVersions: []string{"remote-version"}}}}
}

// Resolving a binding reads the registration and namespace identities. No
// other traffic, including a read of the local namesake, may reach home.
func modWorkloadCalls(t *testing.T, k *kube.Client) int {
	t.Helper()
	count := len(modNonNamespaceActions(k))
	for _, a := range k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
		if get, ok := a.(ktesting.GetAction); !ok || a.GetVerb() != "get" || a.GetResource() != kube.GVRCluster || get.GetName() != "remote" {
			count++
		}
	}
	return count
}

func modNonNamespaceActions(k *kube.Client) []ktesting.Action {
	var calls []ktesting.Action
	for _, action := range k.Typed.(*kubefake.Clientset).Actions() {
		if action.GetVerb() != "get" || action.GetResource().Resource != "namespaces" {
			calls = append(calls, action)
		}
	}
	return calls
}

func TestRegistryRemoteUsesSelectedTemplateAndWritesOnlySelectedServer(t *testing.T) {
	for _, route := range registryRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			home, remote := modClusterFixture("local"), modClusterFixture("remote")
			provider := remoteVersionProvider()
			set := &recordingRegistrySet{provider: provider}
			router := mountClusterModRouter(t, modClusterClients(home, remote), set,
				modRouteUser("remote", "servers:read", "servers:write", "backups:read"), nil)
			response := do(t, router, route.method, route.path+"?cluster=remote", route.body)
			wantStatus := http.StatusOK
			if route.path == "/servers/alpha/modpack" && route.method == http.MethodPost {
				wantStatus = http.StatusAccepted
			}
			if response.Code != wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, wantStatus, response.Body)
			}
			if n := modWorkloadCalls(t, home); n != 0 {
				t.Fatalf("home client saw %d calls", n)
			}
			remoteTyped := modNonNamespaceActions(remote)
			wantTyped := 0
			isModpackPost := route.path == "/servers/alpha/modpack" && route.method == http.MethodPost
			if isModpackPost {
				wantTyped = 1
			}
			if n := len(remoteTyped); n != wantTyped {
				t.Fatalf("remote typed client saw %d calls, want %d; provider credentials must stay central", n, wantTyped)
			}
			if isModpackPost {
				list, ok := remoteTyped[0].(ktesting.ListAction)
				if !ok || list.GetVerb() != "list" || list.GetResource().Resource != "secrets" ||
					list.GetListRestrictions().Labels.String() != "gameplane.local/backup-destination=true" {
					t.Fatalf("remote typed call = %s %s, want list secrets with label gameplane.local/backup-destination=true", remoteTyped[0].GetVerb(), remoteTyped[0].GetResource().Resource)
				}
			}
			switch route.path {
			case "/servers/alpha/mods/registry/providers":
				var got []providerInfo
				if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || len(got) != 1 || !got[0].Available || !got[0].Modpacks {
					t.Fatalf("providers = %s, err = %v", response.Body, err)
				}
			case "/servers/alpha/mods/registry/search":
				if set.config.Community != "remote" || provider.gotSearch.Loader != "remote-loader" || provider.gotSearch.GameVersion != "remote-version" {
					t.Fatalf("wrong provider configuration/filter: %+v %+v", set.config, provider.gotSearch)
				}
			case "/servers/alpha/mods/registry/projects/p1/versions":
				if set.config.Community != "remote" || provider.gotFilter.Loader != "remote-loader" || provider.gotFilter.GameVersion != "remote-version" || provider.gotProject != "p1" {
					t.Fatalf("wrong provider configuration/filter: %+v %+v", set.config, provider.gotFilter)
				}
			case "/servers/alpha/mods/registry/projects/p1/modpack":
				if set.config.Community != "remote" || provider.gotProject != "p1" {
					t.Fatalf("wrong dependency provider: %+v, project = %s", set.config, provider.gotProject)
				}
			case "/servers/alpha/modpack":
				gs, err := remote.GetServer(t.Context(), scope.DefaultNamespace, "alpha")
				if err != nil {
					t.Fatal(err)
				}
				env, _, _ := unstructured.NestedSlice(gs.Object, "spec", "env")
				wantEnv := []any{map[string]any{"name": "KEEP", "value": "remote"}}
				mp, _, _ := unstructured.NestedMap(gs.Object, "spec", "modpack")
				if !reflect.DeepEqual(env, wantEnv) || mp["provider"] != "modrinth" || mp["project"] != "pack" ||
					mp["version"] != "remote-pack" || gs.GetUID() != "remote-uid" || gs.GetResourceVersion() != "17" {
					t.Fatalf("updated wrong server or fields: metadata=%v env=%v modpack=%v", gs.Object["metadata"], env, mp)
				}
			}
		})
	}
}

func TestRegistryRemoteUsesCentralProviderCredentials(t *testing.T) {
	home, remote := modClusterFixture("local"), modClusterFixture("remote")
	tmpl, err := remote.Dynamic.Resource(kube.GVRs["templates"]).Get(t.Context(), "same-template", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedSlice(tmpl.Object, []any{map[string]any{"provider": "curseforge"}}, "spec", "capabilities", "mods", "registry", "providers")
	if _, err := remote.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	keyReads := 0
	set := registry.NewSet("test", func(_ context.Context, provider string) string {
		if provider != "curseforge" {
			t.Fatalf("credential requested for undeclared provider %s", provider)
		}
		keyReads++
		return "test-central-key"
	})
	router := mountClusterModRouter(t, modClusterClients(home, remote), set, modRouteUser("remote", "servers:read"), nil)
	response := do(t, router, http.MethodGet, "/servers/alpha/mods/registry/providers?cluster=remote", nil)
	var providers []providerInfo
	if err := json.Unmarshal(response.Body.Bytes(), &providers); err != nil || response.Code != http.StatusOK || len(providers) != 1 || !providers[0].Available || keyReads == 0 {
		t.Fatalf("central provider unavailable: status=%d body=%s reads=%d err=%v", response.Code, response.Body, keyReads, err)
	}
	if modWorkloadCalls(t, home) != 0 || len(modNonNamespaceActions(remote)) != 0 {
		t.Fatal("remote selection unexpectedly read a cluster credential")
	}
}

// Replace the real, authorized server under the same name immediately
// after middleware dispatch. Track every lookup on the new identity.
func replaceAuthorizedModServer(t *testing.T, k *kube.Client) func() {
	t.Helper()
	return func() {
		d := k.Dynamic.(*dynamicfake.FakeDynamicClient)
		gvr := kube.GVRs["servers"]
		obj, err := d.Tracker().Get(gvr, scope.DefaultNamespace, "alpha")
		if err != nil {
			t.Fatal(err)
		}
		replacement := obj.(*unstructured.Unstructured).DeepCopy()
		replacement.SetUID("replacement")
		replacement.SetResourceVersion("18")
		if err := d.Tracker().Update(gvr, replacement, scope.DefaultNamespace); err != nil {
			t.Fatal(err)
		}
		d.ClearActions()
	}
}

func allClusterModRoutes() []modTestRoute {
	return append(append([]modTestRoute(nil), registryRoutes...),
		modTestRoute{http.MethodGet, "/servers/alpha/mods/ids", nil},
		modTestRoute{http.MethodPut, "/servers/alpha/mods/ids", []ModID{{ID: "new-mod"}}})
}

func TestClusterModRoutesEnforceScopedPermissionsAndOwnership(t *testing.T) {
	for _, route := range allClusterModRoutes() {
		for _, test := range []struct {
			name string
			user *auth.User
			want int
		}{
			{"owner", &auth.User{ID: 42}, http.StatusOK},
			{"retired collaborator", &auth.User{ID: 43}, http.StatusNotFound},
			{"unrelated", &auth.User{ID: 99}, http.StatusNotFound},
			{"local grant", modRouteUser("local", "servers:read", "servers:write"), http.StatusNotFound},
			{"remote read grant", modRouteUser("remote", "servers:read"), http.StatusOK},
		} {
			t.Run(route.method+" "+route.path+"/"+test.name, func(t *testing.T) {
				home, remote := modClusterFixture("local"), modClusterFixture("remote")
				set := &recordingRegistrySet{provider: remoteVersionProvider()}
				router := mountClusterModRouter(t, modClusterClients(home, remote), set, test.user, nil)
				want := test.want
				if test.name == "remote read grant" && route.method != http.MethodGet {
					want = http.StatusForbidden
				}
				if want == http.StatusOK && route.method == http.MethodPost && route.path == "/servers/alpha/modpack" {
					want = http.StatusAccepted
				}
				response := do(t, router, route.method, route.path+"?cluster=remote", route.body)
				if response.Code != want {
					t.Fatalf("status = %d, want %d: %s", response.Code, want, response.Body)
				}
				if modWorkloadCalls(t, home) != 0 {
					t.Fatal("remote request reached the local client")
				}
				if want == http.StatusForbidden || want == http.StatusNotFound {
					if set.calls != 0 {
						t.Fatal("denied request reached a registry provider")
					}
					for _, action := range remote.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
						if action.GetVerb() != "get" || (action.GetResource() != kube.GVRs["servers"] && action.GetResource() != kube.GVRs["templates"]) {
							t.Fatalf("denied request accessed %s %s", action.GetVerb(), action.GetResource())
						}
					}
				}
			})
		}
	}
}

func TestClusterModRoutesRejectReplacementBeforeTemplateOrProviderRead(t *testing.T) {
	for _, route := range allClusterModRoutes() {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			home, remote := modClusterFixture("local"), modClusterFixture("remote")
			set := &recordingRegistrySet{provider: remoteVersionProvider()}
			router := mountClusterModRouter(t, modClusterClients(home, remote), set, &auth.User{ID: 42}, replaceAuthorizedModServer(t, remote))
			response := do(t, router, route.method, route.path+"?cluster=remote", route.body)
			if response.Code != http.StatusNotFound || set.calls != 0 || modWorkloadCalls(t, home) != 0 {
				t.Fatalf("replacement was not refused before effects: status=%d provider calls=%d", response.Code, set.calls)
			}
			actions := remote.Dynamic.(*dynamicfake.FakeDynamicClient).Actions()
			if len(actions) != 1 || actions[0].GetVerb() != "get" || actions[0].GetResource() != kube.GVRs["servers"] {
				t.Fatalf("replacement accessed more than its identity: %v", actions)
			}
		})
	}
}

func TestClusterModRoutesNeverFallBackWhenTargetUnavailable(t *testing.T) {
	for _, route := range allClusterModRoutes() {
		for _, test := range []struct {
			name, query string
			want        int
			missing     bool
			outage      bool
		}{
			{"unknown cluster", "?cluster=unknown", http.StatusNotFound, false, false},
			{"disallowed namespace", "?cluster=remote&namespace=forbidden", http.StatusForbidden, false, false},
			{"missing remote server", "?cluster=remote", http.StatusNotFound, true, false},
			{"remote outage", "?cluster=remote", http.StatusNotFound, false, true},
		} {
			t.Run(route.method+" "+route.path+"/"+test.name, func(t *testing.T) {
				home, remote := modClusterFixture("local"), modClusterFixture("remote")
				if test.missing {
					remote = fakeKubeClient()
				}
				if test.outage {
					remote.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "*", func(ktesting.Action) (bool, runtime.Object, error) {
						return true, nil, errors.New("remote apiserver unavailable")
					})
				}
				set := &recordingRegistrySet{provider: remoteVersionProvider()}
				router := mountClusterModRouter(t, modClusterClients(home, remote), set, modRouteUser("remote", "servers:read", "servers:write"), nil)
				response := do(t, router, route.method, route.path+test.query, route.body)
				if test.want == http.StatusForbidden && (modWorkloadCalls(t, remote) != 0 ||
					!strings.Contains(response.Body.String(), "namespace not permitted")) {
					t.Fatalf("disallowed namespace was resolved or not rejected at the scope boundary: %s", response.Body)
				}
				if response.Code != test.want || modWorkloadCalls(t, home) != 0 || set.calls != 0 {
					t.Fatalf("status=%d want=%d home calls=%d provider calls=%d", response.Code, test.want, modWorkloadCalls(t, home), set.calls)
				}
			})
		}
	}
}

func TestClusterModWritesPreserveIdentityAndSurfaceConflicts(t *testing.T) {
	for _, route := range allClusterModRoutes() {
		if route.method == http.MethodGet {
			continue
		}
		t.Run(route.path, func(t *testing.T) {
			home, remote := modClusterFixture("local"), modClusterFixture("remote")
			updates := 0
			remote.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("update", "gameservers", func(action ktesting.Action) (bool, runtime.Object, error) {
				updates++
				gs := action.(ktesting.UpdateAction).GetObject().(*unstructured.Unstructured)
				if gs.GetUID() != "remote-uid" || gs.GetResourceVersion() != "17" || gs.GetNamespace() != scope.DefaultNamespace {
					t.Fatalf("write lost identity preconditions: %v", gs.Object["metadata"])
				}
				return true, nil, apierrors.NewConflict(kube.GVRs["servers"].GroupResource(), "alpha", errors.New("server changed"))
			})
			router := mountClusterModRouter(t, modClusterClients(home, remote), &recordingRegistrySet{provider: remoteVersionProvider()}, modRouteUser("remote", "servers:read", "servers:write"), nil)
			response := do(t, router, route.method, route.path+"?cluster=remote", route.body)
			if response.Code != http.StatusConflict || updates != retry.DefaultRetry.Steps || modWorkloadCalls(t, home) != 0 {
				t.Fatalf("conflict handling: status=%d updates=%d home calls=%d", response.Code, updates, modWorkloadCalls(t, home))
			}
		})
	}
}
