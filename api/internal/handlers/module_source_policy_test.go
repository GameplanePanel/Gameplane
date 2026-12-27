package handlers

import (
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestInstalledModuleSourceRequiresUpgrade(t *testing.T) {
	const route = "/modules/sources/feed"
	const url = "https://packages.example/feed"
	mod := newModule("private-module", map[string]any{"source": map[string]any{"name": "feed"}, "name": "factorio"})
	src := newSource("feed", nil)
	src.Object["spec"] = moduleSourceSpec("http", url, "", false)
	k := fakeKubeClient(src, mod)
	router := mountModulesRouter(t, k)
	editor := moduleSourceEditor()

	metadata := moduleSourceSpec("http", url, "", false)
	metadata["refreshInterval"] = "2h"
	metadata["allow"] = []string{"factorio", "another"}
	if rr := doWithUser(t, router, http.MethodPut, route, metadata, editor); rr.Code != 200 {
		t.Fatalf("polling and unrelated packages: %d %s", rr.Code, rr.Body)
	}
	for _, next := range []map[string]any{
		{"type": "upload"},
		moduleSourceSpec("http", "https://elsewhere.example/feed", "", false),
		{"type": "http", "http": map[string]any{"url": url}, "allow": []string{"other"}},
	} {
		rr := doWithUser(t, router, http.MethodPut, route, next, editor)
		if rr.Code != 403 || strings.Contains(rr.Body.String(), mod.GetName()) {
			t.Fatalf("source edit changed a live package: %d %s", rr.Code, rr.Body)
		}
	}
	unchanged, err := k.Dynamic.Resource(kube.GVRModuleSource).Get(t.Context(), "feed", metav1.GetOptions{})
	if err != nil || strAt(unchanged, "spec", "http", "url") != url || strAt(unchanged, "spec", "refreshInterval") != "2h" || !sourceAllowsPackage(unchanged, "factorio") {
		t.Fatalf("refusal changed the source: %v %v", unchanged, err)
	}
	editor.Perms[scope.DefaultCluster]["*"]["modules:upgrade"] = struct{}{}
	editor.Perms[scope.DefaultCluster]["*"]["modules:read"] = struct{}{}
	if rr := doWithUser(t, router, http.MethodPut, route, map[string]any{"type": "upload"}, editor); rr.Code != 200 {
		t.Fatalf("upgrade did not authorize replacement: %d %s", rr.Code, rr.Body)
	}
}

func TestRecreatedModuleSourceNeedsUpgradeForOrphan(t *testing.T) {
	mod := newModule("orphan", map[string]any{"source": map[string]any{"name": "feed"}, "name": "factorio"})
	router := mountModulesRouter(t, fakeKubeClient(mod))
	const path = "/modules/sources"
	spec := map[string]any{"name": "feed", "type": "upload"}
	if rr := doWithUser(t, router, http.MethodPost, path, spec, moduleSourceEditor()); rr.Code != 403 {
		t.Fatalf("recreated a source used by an installation: %d %s", rr.Code, rr.Body)
	}
	if rr := doWithUser(t, router, http.MethodPost, path, spec, testAdminUser()); rr.Code != 201 {
		t.Fatalf("authorized recovery: %d %s", rr.Code, rr.Body)
	}
}

func TestModuleSourcePreservesTransparencyRequirement(t *testing.T) {
	const name = "verified-feed"
	const path = "/modules/sources/" + name
	k := fakeKubeClient()
	router := mountModulesRouter(t, k)
	editor := moduleSourceEditor()
	spec := moduleSourceSpec("oci", "ghcr.io/example/modules", "", false)
	spec["name"] = name
	verify := map[string]any{"key": map[string]any{"name": "signing-key"}, "requireTransparencyLog": true}
	spec["verify"] = verify
	if rr := doWithUser(t, router, http.MethodPost, "/modules/sources", spec, editor); rr.Code != 201 {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	check := func(want bool) {
		t.Helper()
		source, err := k.Dynamic.Resource(kube.GVRModuleSource).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		value, _, err := unstructured.NestedBool(source.Object, "spec", "verify", "requireTransparencyLog")
		if err != nil || value != want {
			t.Fatalf("transparency requirement %v, want %v: %v", value, want, err)
		}
	}
	check(true)
	mod := newModule("active", map[string]any{"name": "games", "source": map[string]any{"name": name}})
	if _, err := k.Dynamic.Resource(kube.GVRModule).Create(t.Context(), mod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	// An older client omits the option when editing unrelated entries.
	delete(verify, "requireTransparencyLog")
	spec["oci"].(map[string]any)["modules"] = []any{map[string]any{"name": "games"}, map[string]any{"name": "another"}}
	if rr := doWithUser(t, router, http.MethodPut, path, spec, editor); rr.Code != 200 {
		t.Fatalf("unrelated catalog addition: %d %s", rr.Code, rr.Body)
	}
	check(true)
	verify["requireTransparencyLog"] = false
	if rr := doWithUser(t, router, http.MethodPut, path, spec, editor); rr.Code != 403 {
		t.Fatalf("trust change without upgrade: %d %s", rr.Code, rr.Body)
	}
	check(true)
	if rr := doWithUser(t, router, http.MethodPut, path, spec, testAdminUser()); rr.Code != 200 {
		t.Fatalf("explicit change with upgrade rights: %d %s", rr.Code, rr.Body)
	}
	check(false)
}

func TestSourceCredentialRequiresPrimaryAdminAfterInstallationLookup(t *testing.T) {
	k := fakeKubeClient()
	editor := moduleSourceEditor()
	rt, router := catalogSession(t, k, editor)
	pgBindContext(t.Context(), t, rt.Store, editor.ID, "admin")
	demoted := false
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "modules", func(ktesting.Action) (bool, runtime.Object, error) {
		if !demoted {
			pgBindContext(t.Context(), t, rt.Store, editor.ID, assignedServersOnly)
			demoted = true
		}
		return false, nil, nil
	})

	const path = "/modules/sources"
	body := moduleSourceSpec("http", "https://packages.example/game", "private-pull", false)
	body["name"] = "feed"
	if rr := doWithUser(t, router, http.MethodPost, path, body, editor); !demoted || rr.Code != http.StatusForbidden {
		t.Fatalf("credential link after demotion: %d %s", rr.Code, rr.Body)
	}
	// Keep the editor's scoped grant. The denied request must leave the
	// name available for an ordinary source with no linked credentials.
	delete(body["http"].(map[string]any), "secretRef")
	if rr := doWithUser(t, router, http.MethodPost, path, body, editor); rr.Code != http.StatusCreated {
		t.Fatalf("scoped source creation after demotion: %d %s", rr.Code, rr.Body)
	}
}
