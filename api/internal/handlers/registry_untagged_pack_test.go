package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

// collectionTemplate is shaped like the cs2 module: versions without a loader
// or a game version, and Workshop collections installed by their id.
func collectionTemplate(name string) *unstructured.Unstructured {
	tmpl := modpackTestTemplate(name)
	_ = unstructured.SetNestedSlice(tmpl.Object, []any{
		map[string]any{"id": "5-0-1", "displayName": "Image 5.0.1", "image": "example/cs2:5.0.1", "default": true},
		map[string]any{"id": "4-0-1", "displayName": "Image 4.0.1", "image": "example/cs2:4.0.1"},
	}, "spec", "versions")
	_ = unstructured.SetNestedSlice(tmpl.Object, []any{
		map[string]any{"provider": "steam", "steamAppID": int64(730),
			"modpacks": map[string]any{"refEnv": "CS2_HOST_WORKSHOP_COLLECTION"}},
	}, "spec", "capabilities", "mods", "registry", "providers")
	return tmpl
}

func TestMatchServerVersions_UntaggedPack(t *testing.T) {
	untagged := registry.Version{ID: "latest", Name: "Latest"}
	got := matchServerVersions(collectionTemplate("cs2"), "4-0-1", []registry.Version{untagged})
	if len(got) != 1 || got[0].ServerVersion != "4-0-1" || got[0].CustomVersion != nil {
		t.Errorf("untagged pack = %+v, want it on the server's own version 4-0-1", got)
	}
	tagged := registry.Version{ID: "forge", Loaders: []string{"forge"}, GameVersions: []string{"1.21.1"}}
	if got := matchServerVersions(collectionTemplate("cs2"), "4-0-1", []registry.Version{tagged}); len(got) != 0 {
		t.Errorf("tagged pack = %+v, want none: the server has no loader", got)
	}
	if got := matchServerVersions(allLoadersTemplate("minecraft"), "", []registry.Version{untagged}); len(got) != 0 {
		t.Errorf("untagged pack on a game with loaders = %+v, want none", got)
	}
}

func TestCollectionListsAndInstalls(t *testing.T) {
	k := fakeKubeClient(collectionTemplate("cs2"), serverWithVersion("gameplane-games", "alpha", "cs2", "4-0-1"))
	r := mountRegistryRouter(t, k, fakeSet{p: &versionsProvider{versions: []registry.Version{{ID: "latest", Name: "Latest"}}}})

	for _, query := range []string{"", "&allLoaders=true"} {
		rr := do(t, r, "GET", "/servers/alpha/mods/registry/projects/3518506133/versions?provider=steam&type=modpack"+query, nil)
		var got []registry.Version
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || rr.Code != http.StatusOK || len(got) != 1 || got[0].ID != "latest" {
			t.Errorf("versions%s = %d %s (%v), want latest", query, rr.Code, rr.Body, err)
		}
	}

	rr := modpackReq(t, r, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "steam", "project": "3518506133", "version": "latest", "title": "Maps", "versionName": "Latest"})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("install = %d %s", rr.Code, rr.Body)
	}
	spec := serverSpec(t, k)
	pack, _ := spec["modpack"].(map[string]any)
	if pack["provider"] != "steam" || pack["project"] != "3518506133" || pack["version"] != "latest" || spec["version"] != "4-0-1" {
		t.Errorf("spec = %v, want the collection on the unchanged version 4-0-1", spec)
	}
}
