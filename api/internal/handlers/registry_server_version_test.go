package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

// versionsProvider is a fakeProvider whose Versions returns a fixed list and
// counts its calls, so a test can see whether the handler asked at all.
type versionsProvider struct {
	fakeProvider
	versions []registry.Version
	calls    int
}

func (f *versionsProvider) Versions(_ context.Context, project string, fl registry.Filter) ([]registry.Version, error) {
	f.calls++
	f.gotProject = project
	f.gotFilter = fl
	return f.versions, nil
}

// allLoadersTemplate has a forge entry with no gameVersion (a moving entry)
// ahead of the neoforge default and a forge 1.21.1 entry, so tests can tell
// moving entries, template order and the server's current entry apart.
func allLoadersTemplate(name string) *unstructured.Unstructured {
	tmpl := modpackTestTemplate(name)
	versions, _, _ := unstructured.NestedSlice(tmpl.Object, "spec", "versions")
	versions = append([]any{map[string]any{"id": "forge-latest", "displayName": "Latest Forge", "loader": "forge"}}, versions...)
	versions = append(versions, map[string]any{"id": "1.21.1-forge", "displayName": "1.21.1 Forge", "loader": "forge", "gameVersion": "1.21.1"})
	_ = unstructured.SetNestedSlice(tmpl.Object, versions, "spec", "versions")
	return tmpl
}

func TestMatchServerVersions(t *testing.T) {
	tmpl := allLoadersTemplate("minecraft")
	forgeOnly := registry.Version{ID: "forge-121", Loaders: []string{"forge"}, GameVersions: []string{"1.21.1"}}
	both := registry.Version{ID: "both-121", Loaders: []string{"forge", "neoforge"}, GameVersions: []string{"1.21.1"}}
	cases := []struct {
		name     string
		selected string
		in       []registry.Version
		want     []string // kept IDs
		wantSrv  []string // ServerVersion per kept ID
	}{
		{
			name:    "forge pack on the template's forge entry, skipping the moving entry",
			in:      []registry.Version{forgeOnly},
			want:    []string{"forge-121"},
			wantSrv: []string{"1.21.1-forge"},
		},
		{
			name:    "loader match is case-insensitive",
			in:      []registry.Version{{ID: "nf", Loaders: []string{"NeoForge"}, GameVersions: []string{"1.21.1"}}},
			want:    []string{"nf"},
			wantSrv: []string{"1.21.1-neoforge"},
		},
		{
			name:    "version with no entry for its loader is dropped",
			in:      []registry.Version{{ID: "fab", Loaders: []string{"fabric"}, GameVersions: []string{"1.21.1"}}},
			want:    nil,
			wantSrv: nil,
		},
		{
			name:    "version with no fitting entry runs on the closest entry with its loader and image",
			in:      []registry.Version{{ID: "old", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}}},
			want:    []string{"old"},
			wantSrv: []string{"1.12.2-forge"},
		},
		{
			name:    "moving entry without a gameVersion never matches",
			in:      []registry.Version{{ID: "latest", Loaders: []string{"forge"}, GameVersions: []string{"latest"}}},
			want:    nil,
			wantSrv: nil,
		},
		{
			name:     "server's current entry wins when it fits",
			selected: "1.21.1-forge",
			in:       []registry.Version{both},
			want:     []string{"both-121"},
			wantSrv:  []string{"1.21.1-forge"},
		},
		{
			name:    "server's default entry wins when it fits",
			in:      []registry.Version{both},
			want:    []string{"both-121"},
			wantSrv: []string{"1.21.1-neoforge"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchServerVersions(tmpl, tc.selected, tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("kept %d versions, want %d: %+v", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i].ID != tc.want[i] || got[i].ServerVersion != tc.wantSrv[i] {
					t.Errorf("version %d = %s on %q, want %s on %q", i, got[i].ID, got[i].ServerVersion, tc.want[i], tc.wantSrv[i])
				}
			}
		})
	}
}

func TestMatchServerVersions_NamesEntryDisplayName(t *testing.T) {
	got := matchServerVersions(allLoadersTemplate("minecraft"), "", []registry.Version{
		{ID: "nf", Loaders: []string{"neoforge"}, GameVersions: []string{"1.21.1"}},
	})
	if len(got) != 1 || got[0].ServerVersionName != "1.21.1 NeoForge" {
		t.Fatalf("got %+v, want serverVersionName 1.21.1 NeoForge", got)
	}
}

func TestRegistryVersions_AllLoadersMatchesTemplate(t *testing.T) {
	k := fakeKubeClient(
		allLoadersTemplate("minecraft"),
		serverWithVersion("gameplane-games", "alpha", "minecraft", "1.12.2-forge"),
	)
	fp := &versionsProvider{versions: []registry.Version{
		{ID: "nf", Loaders: []string{"neoforge"}, GameVersions: []string{"1.21.1"}},
		{ID: "fab", Loaders: []string{"fabric"}, GameVersions: []string{"1.21.1"}},
	}}
	r := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := do(t, r, "GET", "/servers/alpha/mods/registry/projects/p1/versions?provider=modrinth&type=modpack&allLoaders=true", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotFilter.Loader != "" || fp.gotFilter.GameVersion != "" || fp.gotFilter.ProjectType != "modpack" {
		t.Errorf("provider filter = %+v, want empty facets with modpack type", fp.gotFilter)
	}
	var got []registry.Version
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].ID != "nf" || got[0].ServerVersion != "1.21.1-neoforge" || got[0].ServerVersionName != "1.21.1 NeoForge" {
		t.Errorf("body = %+v, want only nf on 1.21.1-neoforge", got)
	}
}

func TestRegistryVersions_WithoutAllLoadersKeepsServerFilter(t *testing.T) {
	k := fakeKubeClient(
		allLoadersTemplate("minecraft"),
		serverWithVersion("gameplane-games", "alpha", "minecraft", "1.12.2-forge"),
	)
	fp := &versionsProvider{versions: []registry.Version{{ID: "x"}}}
	r := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := do(t, r, "GET", "/servers/alpha/mods/registry/projects/p1/versions?provider=modrinth&type=modpack", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotFilter.Loader != "forge" || fp.gotFilter.GameVersion != "1.12.2" {
		t.Errorf("provider filter = %+v, want the server's forge 1.12.2", fp.gotFilter)
	}
}

func TestRegistryVersions_AllLoadersIgnoredForMods(t *testing.T) {
	k := fakeKubeClient(
		allLoadersTemplate("minecraft"),
		serverWithVersion("gameplane-games", "alpha", "minecraft", "1.12.2-forge"),
	)
	fp := &versionsProvider{versions: []registry.Version{{ID: "x"}}}
	r := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := do(t, r, "GET", "/servers/alpha/mods/registry/projects/p1/versions?provider=modrinth&type=mod&allLoaders=true", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotFilter.Loader != "forge" || fp.gotFilter.GameVersion != "1.12.2" {
		t.Errorf("provider filter = %+v, want the server's facets for type=mod", fp.gotFilter)
	}
	if strings.Contains(rr.Body.String(), "serverVersion") {
		t.Errorf("type=mod must not add serverVersion: %s", rr.Body)
	}
}

func TestRegistrySearch_AllLoadersDropsFacetsForModpacks(t *testing.T) {
	k := fakeKubeClient(
		allLoadersTemplate("minecraft"),
		serverWithVersion("gameplane-games", "alpha", "minecraft", "1.12.2-forge"),
	)
	fp := &fakeProvider{}
	r := mountRegistryRouter(t, k, fakeSet{p: fp})

	if rr := do(t, r, "GET", "/servers/alpha/mods/registry/search?provider=modrinth&type=modpack&allLoaders=true", nil); rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotSearch.Loader != "" || fp.gotSearch.GameVersion != "" || fp.gotSearch.ProjectType != "modpack" {
		t.Errorf("search query = %+v, want no facets for all-loaders modpacks", fp.gotSearch)
	}

	if rr := do(t, r, "GET", "/servers/alpha/mods/registry/search?provider=modrinth&type=mod&allLoaders=true", nil); rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotSearch.Loader != "forge" || fp.gotSearch.GameVersion != "1.12.2" {
		t.Errorf("type=mod search query = %+v, want the server's facets", fp.gotSearch)
	}
}

// installSwitchFixture is a neoforge 1.21.1 server, and a provider that lists
// the given pack versions for any pack.
func installSwitchFixture(versions []registry.Version) (*kube.Client, *versionsProvider) {
	k := fakeKubeClient(
		allLoadersTemplate("minecraft"),
		serverWithVersion("gameplane-games", "alpha", "minecraft", "1.21.1-neoforge"),
	)
	return k, &versionsProvider{versions: versions}
}

func serverSpecVersion(t *testing.T, k *kube.Client) (version string, hasModpack bool) {
	t.Helper()
	gs, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace("gameplane-games").
		Get(t.Context(), "alpha", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	version, _, _ = unstructured.NestedString(gs.Object, "spec", "version")
	_, hasModpack, _ = unstructured.NestedMap(gs.Object, "spec", "modpack")
	return version, hasModpack
}

func TestInstallModpack_ServerVersionSwitchWritesVersionAndPack(t *testing.T) {
	k, fp := installSwitchFixture([]registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.12.2"}}})
	mount := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "modrinth", "project": "pack", "version": "pack-forge",
		"serverVersion": "1.12.2-forge",
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotFilter.Loader != "forge" || fp.gotFilter.GameVersion != "1.12.2" || fp.gotFilter.ProjectType != "modpack" {
		t.Errorf("provider checked with %+v, want forge/1.12.2 modpack", fp.gotFilter)
	}
	version, hasModpack := serverSpecVersion(t, k)
	if version != "1.12.2-forge" || !hasModpack {
		t.Errorf("spec.version = %q modpack set %v, want 1.12.2-forge with the pack", version, hasModpack)
	}
}

func TestInstallModpack_SameVersionChecksPackWithoutSettingsEdit(t *testing.T) {
	k, fp := installSwitchFixture([]registry.Version{{ID: "pack-neo", Loaders: []string{"neoforge"}, GameVersions: []string{"1.21.1"}}})
	mount := packSwitchRouter(t, k, fp, true)

	rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "modrinth", "project": "pack", "version": "pack-neo",
		"serverVersion": "1.21.1-neoforge",
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.calls != 1 || fp.gotFilter.Loader != "neoforge" || fp.gotFilter.GameVersion != "1.21.1" {
		t.Errorf("provider calls %d, filter %+v, want one check on the current version", fp.calls, fp.gotFilter)
	}
	if version, _ := serverSpecVersion(t, k); version != "1.21.1-neoforge" {
		t.Errorf("spec.version = %q, want unchanged", version)
	}
}

func TestPackWithoutCatalogCredentialDoesNotWrite(t *testing.T) {
	k, _ := installSwitchFixture(nil)
	router := mountRegistryRouter(t, k, fakeSet{absent: true})
	pin := map[string]any{"provider": "curseforge", "project": "pack"}
	check := func(want int) {
		t.Helper()
		rr := modpackReq(t, router, http.MethodPost, "/servers/alpha/modpack", pin)
		if rr.Code != want {
			t.Fatalf("POST %v: got %d %s, want %d", pin, rr.Code, rr.Body, want)
		}
		if version, installed := serverSpecVersion(t, k); version != "1.21.1-neoforge" || installed {
			t.Fatalf("rejection changed server: version=%q installed=%t", version, installed)
		}
	}
	check(http.StatusBadRequest)
	pin["version"] = "pinned"
	check(http.StatusNotImplemented)
}

func TestInstallModpack_ServerVersionRejects(t *testing.T) {
	forgePack := []registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.12.2"}}}
	cases := []struct {
		name string
		body map[string]any
		// versions overrides the provider's list when set.
		versions []registry.Version
	}{
		{
			name:     "pack version missing for that server version",
			body:     map[string]any{"provider": "modrinth", "project": "pack", "version": "other", "serverVersion": "1.12.2-forge"},
			versions: forgePack,
		},
		{
			name:     "server version is not a template entry",
			body:     map[string]any{"provider": "modrinth", "project": "pack", "version": "pack-forge", "serverVersion": "9.9-nothing"},
			versions: forgePack,
		},
		{
			name:     "moving entry without a gameVersion",
			body:     map[string]any{"provider": "modrinth", "project": "pack", "version": "pack-forge", "serverVersion": "forge-latest"},
			versions: forgePack,
		},
		{
			name: "switch without a pack version",
			// The legacy ref body carries no version, so the switch has no pack version to check.
			body:     map[string]any{"provider": "modrinth", "ref": "pack", "serverVersion": "1.12.2-forge"},
			versions: forgePack,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, fp := installSwitchFixture(tc.versions)
			mount := mountRegistryRouter(t, k, fakeSet{p: fp})
			rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", tc.body)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("got %d %s, want 400", rr.Code, rr.Body)
			}
			if !strings.Contains(rr.Body.String(), "server.modpack.server_version_mismatch") {
				t.Errorf("body %s does not carry server.modpack.server_version_mismatch", rr.Body)
			}
			if version, hasModpack := serverSpecVersion(t, k); version != "1.21.1-neoforge" || hasModpack {
				t.Errorf("rejected install changed the server: version %q, modpack set %v", version, hasModpack)
			}
		})
	}
}

// A switch to an image that needs the CurseForge key is blocked by that
// entry's image, even though the current entry's image would not be.
func TestInstallModpack_ServerVersionSwitchChecksTargetImageKey(t *testing.T) {
	k := fakeKubeClient(
		allLoadersTemplate("minecraft"),
		serverWithVersion("gameplane-games", "alpha", "minecraft", "1.21.1-neoforge"),
	)
	fp := &versionsProvider{versions: []registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.12.2"}}}}
	mount := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "curseforge", "project": "pack", "version": "pack-forge", "serverVersion": "1.12.2-forge",
	})
	if rr.Code != http.StatusConflict || fp.calls != 0 || problemID(t, rr) != "server.modpack.key_required" {
		t.Fatalf("got %d %s, want 409 key_required from the 1.12.2 image", rr.Code, rr.Body)
	}
	if version, hasModpack := serverSpecVersion(t, k); version != "1.21.1-neoforge" || hasModpack {
		t.Errorf("blocked install changed the server: version %q, modpack set %v", version, hasModpack)
	}
}

// The provider can return the requested pack version with loader or game
// version tags that do not fit the target entry; the install must still refuse.
func TestInstallModpack_ServerVersionRejectsUnfittingVersion(t *testing.T) {
	cases := []struct {
		name    string
		version registry.Version
	}{
		{
			name:    "loader tag the entry does not run",
			version: registry.Version{ID: "pack-forge", Loaders: []string{"paper"}, GameVersions: []string{"1.12.2"}},
		},
		{
			name:    "no loader tag",
			version: registry.Version{ID: "pack-forge", GameVersions: []string{"1.12.2"}},
		},
		{
			name:    "game version that needs another image than the entry's",
			version: registry.Version{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.21.1"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, fp := installSwitchFixture([]registry.Version{tc.version})
			// Admit the target image first so this test reaches the provider's version check.
			mount, rt := localContentRouter(t, k)
			key := managedKeySecret()
			key.UID, key.ResourceVersion = "registry-key", "1"
			key.Annotations = map[string]string{curseforgeShareAnnotation: "true"}
			if _, err := k.Typed.CoreV1().Secrets(key.Namespace).Create(t.Context(), key, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			MountRegistryWithOptions(mount, rt.Registry, fakeSet{p: fp}, RegistryOptions{Home: k, ControlNS: key.Namespace})
			rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
				"provider": "curseforge", "project": "pack", "version": "pack-forge",
				"serverVersion": "1.12.2-forge",
			})
			if rr.Code != http.StatusBadRequest || fp.calls == 0 {
				t.Fatalf("got %d %s with %d provider calls, want 400 after version lookup", rr.Code, rr.Body, fp.calls)
			}
			if !strings.Contains(rr.Body.String(), "server.modpack.server_version_mismatch") {
				t.Errorf("body %s does not carry server.modpack.server_version_mismatch", rr.Body)
			}
			if version, hasModpack := serverSpecVersion(t, k); version != "1.21.1-neoforge" || hasModpack {
				t.Errorf("rejected install changed the server: version %q, modpack set %v", version, hasModpack)
			}
		})
	}
}

// With key sharing off, a CurseForge template entry whose image needs the key
// is never named by the all-loaders browse, so a pack version only that entry
// fits is dropped, and a version that also fits an unblocked entry names that
// entry even when the server currently runs the blocked one.
func TestRegistryVersions_AllLoadersSkipsKeyBlockedEntries(t *testing.T) {
	forgeOnly := registry.Version{ID: "forge-only", Loaders: []string{"forge"}, GameVersions: []string{"1.12.2"}}
	both := registry.Version{ID: "both", Loaders: []string{"forge", "neoforge"}, GameVersions: []string{"1.12.2", "1.21.1"}}
	cases := []struct {
		name     string
		selected string
		want     []string
		wantSrv  []string
	}{
		{
			name:     "blocked forge entry is not offered for a forge-only version",
			selected: "1.21.1-neoforge",
			want:     []string{"both"},
			wantSrv:  []string{"1.21.1-neoforge"},
		},
		{
			name:     "blocked current entry is not preferred",
			selected: "1.12.2-forge",
			want:     []string{"both"},
			wantSrv:  []string{"1.21.1-neoforge"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := fakeKubeClient(
				allLoadersTemplate("minecraft"),
				serverWithVersion("gameplane-games", "alpha", "minecraft", tc.selected),
			)
			fp := &versionsProvider{versions: []registry.Version{forgeOnly, both}}
			r := mountRegistryRouter(t, k, fakeSet{p: fp})

			rr := do(t, r, "GET", "/servers/alpha/mods/registry/projects/p1/versions?provider=curseforge&type=modpack&allLoaders=true", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("got %d %s", rr.Code, rr.Body)
			}
			var got []registry.Version
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("kept %+v, want IDs %v", got, tc.want)
			}
			for i := range got {
				if got[i].ID != tc.want[i] || got[i].ServerVersion != tc.wantSrv[i] {
					t.Errorf("version %d = %s on %q, want %s on %q", i, got[i].ID, got[i].ServerVersion, tc.want[i], tc.wantSrv[i])
				}
			}
			if strings.Contains(rr.Body.String(), "1.12.2-forge") {
				t.Errorf("blocked entry named in body: %s", rr.Body)
			}
		})
	}
}

// Use a real non-admin fleet grant and an explicit per-server Block. A
// settings denial must not depend on losing the pack permission as well.
func packSwitchRouter(t *testing.T, k *kube.Client, fp *versionsProvider, block bool) http.Handler {
	t.Helper()
	if !block {
		return mountRegistryRouter(t, k, fakeSet{p: fp})
	}
	rt := fakeWorkloadRuntime(t, k, "local")
	seedRole(t, rt.Store, "pack-manager", "servers:read", "servers:write")
	actor := workloadTestActor(t, rt.Store, "pack-manager", "pack-manager")
	if err := blockVersionEdit(t.Context(), rt, actor.ID, "alpha", "uid-alpha"); err != nil {
		t.Fatal(err)
	}
	r := contentRouter(rt, actor)
	MountRegistryWithRegistry(r, rt.Registry, fakeSet{p: fp})
	return r
}

func blockVersionEdit(ctx context.Context, rt *access.Runtime, actor int64, server, uid string) error {
	_, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('deny-version',?,'local','local-generation','gameplane-games','uid-gameplane-games',?,?,'settings.version.edit','[]')`, actor, server, uid)
	return err
}

func TestInstallModpack_ServerVersionSwitchNeedsVersionEdit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		reason string
	}{
		{"version blocked", http.StatusForbidden, "server.modpack.server_version_forbidden"},
		{"no user", http.StatusUnauthorized, "server.common.unauthenticated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, fp := installSwitchFixture([]registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.12.2"}}})
			var mount http.Handler
			if tc.status == http.StatusUnauthorized {
				rt := fakeWorkloadRuntime(t, k, "local")
				r := contentRouter(rt, nil)
				MountRegistryWithRegistry(r, rt.Registry, fakeSet{p: fp})
				mount = r
			} else {
				mount = packSwitchRouter(t, k, fp, true)
			}
			rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
				"provider": "modrinth", "project": "pack", "version": "pack-forge",
				"serverVersion": "1.12.2-forge",
			})
			if rr.Code != tc.status || problemID(t, rr) != tc.reason || fp.calls != 0 {
				t.Fatalf("got %d %s after %d provider calls, want %d %s before lookup", rr.Code, rr.Body, fp.calls, tc.status, tc.reason)
			}
			if version, hasModpack := serverSpecVersion(t, k); version != "1.21.1-neoforge" || hasModpack {
				t.Errorf("spec.version = %q modpack set %v, want unchanged", version, hasModpack)
			}
		})
	}
}

// closestTemplate mirrors the minecraft-java catalog's Java lines: the last
// Java 8 entry (1.16.5), Java 17 entries up to 1.20.4 and Java 21 from 1.21.1.
func closestTemplate() *unstructured.Unstructured {
	entry := func(id, loader, gameVersion, tag string) any {
		return map[string]any{"id": id, "displayName": id, "loader": loader, "gameVersion": gameVersion,
			"image": "itzg/minecraft-server:" + tag + "@sha256:0123"}
	}
	return newTemplateObj("minecraft", nil, []any{
		map[string]any{"id": "latest-fabric", "displayName": "Latest", "loader": "fabric", "image": "itzg/minecraft-server:java25"},
		entry("1.21.4-forge", "forge", "1.21.4", "java21"),
		entry("1.21.1-neoforge", "neoforge", "1.21.1", "java21"),
		entry("1.20.4-forge", "forge", "1.20.4", "java17"),
		entry("1.20.1-forge", "forge", "1.20.1", "java17"),
		entry("1.19.4-forge", "forge", "1.19.4", "java17"),
		entry("1.18.2-forge", "forge", "1.18.2", "java17"),
		entry("1.16.5-forge", "forge", "1.16.5", "java8-multiarch"),
		entry("1.16.5-paper", "paper", "1.16.5", "java8-multiarch"),
	})
}

// FR-014 closest entry: a pack version no entry fits runs on the entry with
// its loader on the image its Minecraft version needs, nearest at or above.
func TestMatchServerVersions_ClosestEntry(t *testing.T) {
	cases := []struct {
		name     string
		selected string
		in       registry.Version
		wantSrv  string // "" means dropped
	}{
		{name: "1.19.2 forge runs on 1.19.4 forge", in: registry.Version{ID: "atm8", Loaders: []string{"forge"}, GameVersions: []string{"1.19.2"}}, wantSrv: "1.19.4-forge"},
		{name: "1.12.2 forge runs on the Java 8 entry", in: registry.Version{ID: "old", Loaders: []string{"forge"}, GameVersions: []string{"1.12.2"}}, wantSrv: "1.16.5-forge"},
		{name: "1.7.10 forge runs on the Java 8 entry", in: registry.Version{ID: "older", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}}, wantSrv: "1.16.5-forge"},
		{name: "1.17.1 forge needs the newer Java line", in: registry.Version{ID: "j16", Loaders: []string{"forge"}, GameVersions: []string{"1.17.1"}}, wantSrv: "1.18.2-forge"},
		{name: "1.20.6 forge needs Java 21", in: registry.Version{ID: "j21", Loaders: []string{"forge"}, GameVersions: []string{"1.20.6"}}, wantSrv: "1.21.4-forge"},
		{name: "newer than every entry runs on the newest image", in: registry.Version{ID: "new", Loaders: []string{"forge"}, GameVersions: []string{"1.21.8"}}, wantSrv: "1.21.4-forge"},
		{name: "current entry on the same image is kept", selected: "1.20.1-forge", in: registry.Version{ID: "atm8", Loaders: []string{"forge"}, GameVersions: []string{"1.19.2"}}, wantSrv: "1.20.1-forge"},
		{name: "no entry with the loader on that image", in: registry.Version{ID: "nf", Loaders: []string{"neoforge"}, GameVersions: []string{"1.20.1"}}},
		{name: "no entry with the loader at all", in: registry.Version{ID: "fab", Loaders: []string{"fabric"}, GameVersions: []string{"1.19.2"}}},
		{name: "unparsable game versions are skipped", in: registry.Version{ID: "cf", Loaders: []string{"forge"}, GameVersions: []string{"Forge", "1.19-pre1", "1.19.2"}}, wantSrv: "1.19.4-forge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchServerVersions(closestTemplate(), tc.selected, []registry.Version{tc.in})
			if tc.wantSrv == "" {
				if len(got) != 0 {
					t.Fatalf("kept %+v, want it dropped", got)
				}
				return
			}
			if len(got) != 1 || got[0].ServerVersion != tc.wantSrv {
				t.Fatalf("got %+v, want %s on %s", got, tc.in.ID, tc.wantSrv)
			}
		})
	}
}

// An install that switches to the closest entry is accepted after a second,
// loader-only provider check, and writes that entry with the pack.
func TestInstallModpack_ServerVersionSwitchToClosestEntry(t *testing.T) {
	k, fp := installSwitchFixture([]registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}}})
	mount := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "modrinth", "project": "pack", "version": "pack-forge",
		"serverVersion": "1.12.2-forge",
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.calls != 2 || fp.gotFilter.Loader != "forge" || fp.gotFilter.GameVersion != "" {
		t.Errorf("provider calls %d, last filter %+v, want 2 calls ending loader-only forge", fp.calls, fp.gotFilter)
	}
	if version, hasModpack := serverSpecVersion(t, k); version != "1.12.2-forge" || !hasModpack {
		t.Errorf("spec.version = %q modpack set %v, want 1.12.2-forge with the pack", version, hasModpack)
	}
}
