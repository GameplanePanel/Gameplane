package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func sourceWithPackage(source, latest string, versions ...string) *unstructured.Unstructured {
	pkg := map[string]any{"name": "arena", "latestVersion": latest}
	_ = unstructured.SetNestedStringSlice(pkg, versions, "versions")
	src := newSource(source, []any{pkg})
	src.SetUID(types.UID(source + "-uid"))
	return src
}

func TestModuleCatalogVersionsBelongToEachSource(t *testing.T) {
	a := sourceWithPackage("a", "1.2.0", "1.1.0", "1.2.0", "1.1.0")
	a.Object["spec"] = moduleSourceSpec("git", "https://private.example/secret", "secret-ref", false)
	a.Object["status"].(map[string]any)["modules"] = []any{
		map[string]any{"name": "arena", "digest": "old-digest", "reference": "private-location", "latestVersion": "1.2.0", "versions": []any{"1.1.0", "1.2.0", "1.1.0"}},
		map[string]any{"name": "other", "latestVersion": "8.0.0", "versions": []any{"8.0.0"}},
	}
	b := sourceWithPackage("b", "2.0.0", "2.0.0")
	stub := sourceWithPackage("stub", "")
	gone := sourceWithPackage("gone", "4.0.0", "4.0.0")
	now := metav1.Now()
	gone.SetDeletionTimestamp(&now)
	denied := sourceWithPackage("excluded", "3.0.0", "3.0.0")
	denied.Object["spec"] = map[string]any{"type": "upload", "allow": []any{"other"}}
	k := fakeKubeClient(a, b, stub, gone, denied)
	router := mountModulesRouter(t, k)
	user := &auth.User{ID: 54, Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": {"modules:catalog:read": {}, "modules:installed:read": {}, "modules:install": {}}}}}
	rr := doWithUser(t, router, http.MethodGet, "/modules/catalog", nil, user)
	if rr.Code != 200 || strings.Contains(rr.Body.String(), "private") || strings.Contains(rr.Body.String(), "old-digest") || strings.Contains(rr.Body.String(), "secret-ref") {
		t.Fatalf("catalog: %d %s", rr.Code, rr.Body)
	}
	var out catalogResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 2 || out.Items[0].Name != "arena" || out.Items[0].LatestVersion != "2.0.0" || len(out.Items[0].Sources) != 3 {
		t.Fatalf("catalog entries: %+v", out.Items)
	}
	for _, ref := range out.Items[0].Sources {
		var want []string
		var latest string
		switch ref.Name {
		case "a":
			want = []string{"1.2.0", "1.1.0"}
			latest = "1.2.0"
		case "b":
			want = []string{"2.0.0"}
			latest = "2.0.0"
		case "stub":
		default:
			t.Fatalf("unexpected source: %#v", ref)
		}
		if ref.Versions == nil || !slices.Equal(ref.Versions, want) || ref.LatestVersion != latest {
			t.Errorf("wrong source versions: %#v", ref)
		}
	}
	for _, in := range []installRequest{
		{Source: "a", Module: "arena", Version: "2.0.0"},
		{Source: "a", Module: "arena", Version: "8.0.0"},
		{Source: "stub", Module: "arena"},
		{Source: "gone", Module: "arena", Version: "4.0.0"},
		{Source: "excluded", Module: "arena", Version: "3.0.0"},
	} {
		if rr := doWithUser(t, router, http.MethodPost, "/modules", in, user); rr.Code != 403 {
			t.Errorf("unavailable package accepted: %#v => %d %s", in, rr.Code, rr.Body)
		}
	}
	if rr := doWithUser(t, router, http.MethodPost, "/modules", installRequest{Source: "b", Module: "arena"}, user); rr.Code != 201 {
		t.Fatalf("available latest rejected: %d %s", rr.Code, rr.Body)
	}
}

func TestModuleOperationsConcealUnrelatedResources(t *testing.T) {
	src := newUploadSource("uploads")
	mod := newModuleWithStatus("secret-install", map[string]any{"name": "bundle", "source": map[string]any{"name": "uploads"}}, map[string]any{"appliedTemplate": "arena", "lastError": "in use by private-server", "conditions": []any{map[string]any{"type": "Ready", "reason": "InUse", "message": "private-server"}}})
	gs := newServerObj(scope.DefaultNamespace, "private-server")
	_ = unstructured.SetNestedField(gs.Object, "arena", "spec", "templateRef", "name")
	testObjectIdentity(gs)
	tmpl := templateObj("arena", nil)
	testObjectIdentity(tmpl)
	k := fakeKubeClient(src, mod, gs, tmpl)
	router := mountModulesRouter(t, k)
	editor := moduleSourceEditor()
	for _, target := range []string{"/modules/sources/uploads", "/modules/sources/uploads/upload/bundle"} {
		if rr := doWithUser(t, router, http.MethodDelete, target, nil, editor); rr.Code != 409 || strings.Contains(rr.Body.String(), "secret-install") {
			t.Errorf("exposed installation via %s: %d %s", target, rr.Code, rr.Body)
		}
	}
	viewer := inventoryUser(scope.DefaultCluster, "*", "modules:read")
	viewer.Perms[scope.DefaultCluster]["*"]["modules:uninstall"] = struct{}{}
	for _, target := range []string{"/modules", "/modules/secret-install", "/modules/catalog"} {
		if rr := doWithUser(t, router, http.MethodGet, target, nil, viewer); rr.Code != 200 || strings.Contains(rr.Body.String(), "private-server") {
			t.Errorf("unverified server through %s: %d %s", target, rr.Code, rr.Body)
		}
	}
	if rr := doWithUser(t, router, http.MethodDelete, "/modules/secret-install", nil, viewer); rr.Code != 409 || strings.Contains(rr.Body.String(), "private-server") {
		t.Fatalf("unverified server in blocker: %d %s", rr.Code, rr.Body)
	}
}
