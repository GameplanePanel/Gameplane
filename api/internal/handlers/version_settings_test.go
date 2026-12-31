package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

const versionBase = "/servers/arena"

type versionFixture struct {
	handler  http.Handler
	k        *kube.Client
	server   *unstructured.Unstructured
	provider *changingCatalog
	deny     func(context.Context, string) error
}

func versionRouter(t *testing.T) versionFixture {
	t.Helper()
	return versionRouterFor(t, false)
}

func versionRouterFor(t *testing.T, admin bool) versionFixture {
	t.Helper()
	rt, user, k, gs := contentTestPlacement(t)
	if admin {
		user = workloadTestActor(t, rt.Store, "image-admin", "admin")
	}
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl.Object["spec"] = customTemplate("game").Object["spec"]
	if _, err = templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	provider := &changingCatalog{}
	set := fakeSet{p: provider}
	r := contentRouter(rt, user)
	MountFleet(r, rt.Registry, rt.Store)
	MountRegistryWithRegistry(r, rt.Registry, set)
	MountModIDsWithRegistry(r, rt.Registry)
	MountResourcesWithContent(r, rt.Registry, rt.Store, nil, set, "control")
	MountServerSettingsWithContent(r, rt.Registry, nil, set, RegistryOptions{})
	return versionFixture{handler: r, k: k, server: gs, provider: provider, deny: func(ctx context.Context, action string) error {
		return blockContentAction(ctx, rt, user.ID, action)
	}}
}

func (f versionFixture) check(t *testing.T, selection, project string) {
	t.Helper()
	got, err := f.k.GetServer(t.Context(), f.server.GetNamespace(), f.server.GetName())
	if err != nil {
		t.Fatal(err)
	}
	id, ok := access.SelectedVersion(got)
	if !ok || id != selection || strAt(got, "spec", "modpack", "project") != project {
		t.Fatalf("want version %q and pack %q, got %#v", selection, project, got.Object["spec"])
	}
}

func (f versionFixture) preview(t *testing.T, req previewRequest, allow bool) {
	t.Helper()
	body := map[string]any{"expectedUid": string(f.server.GetUID()), "requests": []previewRequest{req}}
	rr := do(t, f.handler, "POST", versionBase+"/access/preview", body)
	var decisions []access.Decision
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || (decisions[0].Status == access.Permitted) != allow {
		t.Fatalf("preview %+v allowed=%v: %d %s", req, allow, rr.Code, rr.Body)
	}
}

func (f versionFixture) putVersion(t *testing.T, id any, want int) {
	t.Helper()
	body := sectionData{UID: string(f.server.GetUID()), ResourceVersion: f.server.GetResourceVersion(), Fields: map[string]any{"version": id}}
	rr := do(t, f.handler, "PUT", versionBase+"/settings/version", body)
	if rr.Code != want {
		t.Fatalf("version %v got %d, want %d: %s", id, rr.Code, want, rr.Body)
	}
}

func assertVersionChoices(t *testing.T, choices map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(choices)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"versionEnv", "sha256:", "itzg/", "private-env", "CF_API_KEY", `"env":`, `"image":`} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("private %q in %s", private, encoded)
		}
	}
	rule, _ := choices["customVersion"].(map[string]any)
	versions, _ := choices["versions"].([]any)
	if rule["selectionOnly"] != true || len(versions) != 1 {
		t.Fatalf("incomplete choices %s", encoded)
	}
	v, _ := versions[0].(map[string]any)
	if v["id"] != "1.21.1-neoforge" || v["default"] != true || v["loader"] != "neoforge" || v["displayName"] != "1.21.1 NeoForge" || v["gameVersion"] != "1.21.1" {
		t.Fatalf("catalog metadata lost: %s", encoded)
	}
	for _, field := range []string{`"runtimeTag":"java8"`, `"below":"1.17"`, `"runtimeTag":"java21"`, `"displayName":"Forge"`, `"loader":"fabric"`} {
		if !strings.Contains(string(encoded), field) {
			t.Fatalf("missing %q in %s", field, encoded)
		}
	}
}

func TestScopedVersionChoices(t *testing.T) {
	f := versionRouter(t)
	tmpl, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	spec := tmpl.Object["spec"].(map[string]any)
	custom := spec["customVersion"].(map[string]any)
	loaders := custom["loaders"].([]any)
	loaders[0].(map[string]any)["env"] = []any{map[string]any{"name": "GAME", "value": "private-env"}}
	projected := placementTemplate(*tmpl)
	assertVersionChoices(t, projected.Object["spec"].(map[string]any))
	custom["versionEnv"] = "CF_API_KEY"
	if choices := access.VersionChoices(spec); choices["customVersion"] != nil || choices["versions"] == nil {
		t.Fatalf("unsafe rule or missing catalog: %v", choices)
	}

	template := func() map[string]any {
		t.Helper()
		rr := do(t, f.handler, "GET", versionBase+"/template", nil)
		var result unstructured.Unstructured
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &result) != nil {
			t.Fatalf("template %d %s", rr.Code, rr.Body)
		}
		return result.Object["spec"].(map[string]any)
	}
	assertVersionChoices(t, template())
	f.putVersion(t, "1.7.10+forge", 200)
	if err := f.deny(t.Context(), "settings.version.view"); err != nil {
		t.Fatal(err)
	}
	limited := template()
	loader, _, err := unstructured.NestedString(limited, "capabilities", "mods", "activeLoader")
	if err != nil || loader != "forge" || limited["customVersion"] != nil || limited["versions"] != nil {
		t.Fatalf("expected only a content loader, got %#v", limited)
	}
	if rr := do(t, f.handler, "GET", versionBase+"/settings/version", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("version read: %d %s", rr.Code, rr.Body)
	}
}

func TestVersionAndImageEditorHints(t *testing.T) {
	for _, admin := range []bool{false, true} {
		f := versionRouterFor(t, admin)
		for _, blocked := range []bool{false, true} {
			if blocked {
				if err := f.deny(t.Context(), "settings.version.edit"); err != nil {
					t.Fatal(err)
				}
			}
			rr := do(t, f.handler, "GET", versionBase+"/access", nil)
			var result struct {
				Override bool     `json:"canOverrideImage"`
				Actions  []string `json:"availableActions"`
			}
			if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &result) != nil ||
				result.Override != (admin && !blocked) || !slices.Contains(result.Actions, "settings.version.view") ||
				slices.Contains(result.Actions, "settings.version.edit") != !blocked {
				t.Fatalf("admin=%t blocked=%t %d %s", admin, blocked, rr.Code, rr.Body)
			}
			// Blocks apply to a primary admin's ordinary server actions too.
			// Compare the editor hints to preview and actual dispatch.
			f.preview(t, previewRequest{
				Action: "settings.version.edit", Selector: sa.Selector{Field: "version"},
				Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/version"},
				Value:     "1.7.10+forge",
			}, !blocked)
			if blocked {
				f.putVersion(t, "1.7.10+forge", http.StatusForbidden)
				desired := f.server.DeepCopy()
				desired.Object["spec"].(map[string]any)["image"] = "example.invalid/game:custom"
				if got := do(t, f.handler, http.MethodPut, versionBase, desired); got.Code != http.StatusForbidden {
					t.Fatalf("image override after Block: %d %s", got.Code, got.Body)
				}
				f.check(t, "", "")
			}
		}
	}
}

func TestTypedSettingsAndPreviewShareVersionRules(t *testing.T) {
	f := versionRouter(t)
	req := previewRequest{Action: "settings.version.edit", Selector: sa.Selector{Field: "version"}, Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/version"}}
	for _, bad := range []any{"1.21.4+quilt", "1.21.4+fabric+forge", "missing", map[string]any{"version": "1.7.10", "loader": "forge"}} {
		req.Value = bad
		f.preview(t, req, false)
		f.putVersion(t, bad, 403)
	}
	f.check(t, "", "")
	for _, id := range []string{"1.7.10+forge", "1.21.1-neoforge", "1.21.4+fabric"} {
		req.Value = id
		f.preview(t, req, true)
		f.putVersion(t, id, 200)
		f.check(t, id, "")
		rr := do(t, f.handler, "GET", versionBase+"/settings/version", nil)
		var data sectionData
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &data) != nil || data.Fields["version"] != id || !data.Controls["version"].Editable {
			t.Fatalf("expected %s: %d %s", id, rr.Code, rr.Body)
		}
		assertVersionChoices(t, data.Controls["version"].VersionChoices)
		f.server.SetResourceVersion(data.ResourceVersion)
	}
	if err := f.deny(t.Context(), "settings.version.edit"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []any{"1.20+forge", "1.21.1-neoforge", nil} {
		req.Value = id
		f.preview(t, req, false)
		f.putVersion(t, id, 403)
	}
	f.check(t, "1.21.4+fabric", "")
}

func TestVersionBlockOnPackPreviewAndCommit(t *testing.T) {
	for _, mode := range []string{"direct", "full"} {
		for _, when := range []string{"before", "during", "allowed"} {
			t.Run(mode+"/"+when, func(t *testing.T) {
				f := versionRouter(t)
				block := func(ctx context.Context) error { return f.deny(ctx, "settings.version.edit") }
				if when == "before" {
					if err := block(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				choice := map[string]any{"version": "1.21.4", "loader": "fabric"}
				pack := map[string]any{"provider": "modrinth", "project": "selected", "version": "v1", "customVersion": choice}
				req := previewRequest{Action: "content.packInstall", Operation: sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/modpack"}, Value: pack}
				f.preview(t, req, when != "before")
				if when == "during" {
					f.provider.change = block
				}
				method, path, input, want := "POST", versionBase+"/modpack", any(pack), 202
				if mode == "full" {
					delete(pack, "customVersion")
					desired := f.server.DeepCopy()
					spec := desired.Object["spec"].(map[string]any)
					spec["customVersion"], spec["modpack"] = choice, pack
					method, path, input, want = "PUT", versionBase, desired, 200
				}
				if when != "allowed" {
					want = 403
				}
				rr := do(t, f.handler, method, path, input)
				if rr.Code != want {
					t.Fatalf("got %d, want %d: %s", rr.Code, want, rr.Body)
				}
				if when == "before" && f.provider.gotProject != "" || when == "during" && f.provider.change != nil {
					t.Fatal("registry lookup crossed authorization boundary")
				}
				if when == "allowed" {
					f.check(t, "1.21.4+fabric", "selected")
				} else {
					f.check(t, "", "")
				}
			})
		}
	}
}

func TestVersionViewBlockPreservesOmittedSelection(t *testing.T) {
	f := versionRouter(t)
	f.putVersion(t, "1.7.10+forge", 200)
	if err := f.deny(t.Context(), "settings.version.view"); err != nil {
		t.Fatal(err)
	}
	rr := do(t, f.handler, "GET", versionBase, nil)
	var obj unstructured.Unstructured
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &obj) != nil {
		t.Fatalf("read %d %s", rr.Code, rr.Body)
	}
	for _, field := range []string{"version", "customVersion"} {
		if _, ok, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", field); ok || err != nil {
			t.Fatalf("exposed %s in %s", field, rr.Body)
		}
	}
	desired := f.server.DeepCopy()
	desired.SetResourceVersion(obj.GetResourceVersion())
	desired.SetAnnotations(map[string]string{"gameplane.local/description": "changed"})
	if rr = do(t, f.handler, "PUT", versionBase, desired); rr.Code != 200 {
		t.Fatalf("unrelated save %d %s", rr.Code, rr.Body)
	}
	for _, id := range []string{"1.7.10+forge", "1.21.4+fabric"} {
		if err := setServerVersion(desired, id); err != nil {
			t.Fatal(err)
		}
		if rr = do(t, f.handler, "PUT", versionBase, desired); rr.Code != 403 {
			t.Fatalf("hidden selection %q %d %s", id, rr.Code, rr.Body)
		}
	}
	if rr := do(t, f.handler, "GET", versionBase+"/mods/registry/projects/p1/versions?provider=modrinth&type=modpack&allLoaders=true", nil); rr.Code != http.StatusForbidden || f.provider.gotProject != "" {
		t.Fatalf("disclosed version or contacted provider: %d %s", rr.Code, rr.Body)
	}
	for _, version := range []string{"1.7.10", "1.21.4"} {
		body := map[string]any{"provider": "modrinth", "project": "p1", "version": "v1", "customVersion": map[string]any{"loader": "forge", "version": version}}
		if rr := do(t, f.handler, "POST", versionBase+"/modpack", body); rr.Code != http.StatusForbidden || f.provider.gotProject != "" {
			t.Fatalf("hidden selection %q: %d %s", version, rr.Code, rr.Body)
		}
	}
	f.check(t, "1.7.10+forge", "")
}

func TestBlockedContentCannotProbeWriteCapabilities(t *testing.T) {
	f := versionRouter(t)
	if err := f.deny(t.Context(), "content.view"); err != nil {
		t.Fatal(err)
	}
	for path, method := range map[string]string{"/mods/ids": "PUT", "/modpack?provider=unknown": "POST", "/modpack": "DELETE"} {
		if rr := do(t, f.handler, method, versionBase+path, nil); rr.Code != 403 {
			t.Fatalf("%s %s returned %d %s", method, path, rr.Code, rr.Body)
		}
	}
	f.check(t, "", "")
}
