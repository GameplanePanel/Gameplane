package handlers

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

// customRule is a minecraft-java style spec.customVersion (spec 050): forge
// and fabric, Java 8 below 1.17, Java 21 above.
func customRule() map[string]any {
	return map[string]any{
		"pattern":    `^1\.[0-9]{1,2}(\.[0-9]{1,2})?$`,
		"versionEnv": "VERSION",
		"loaders": []any{
			map[string]any{"loader": "forge", "displayName": "Forge"},
			map[string]any{"loader": "fabric", "displayName": "Fabric"},
		},
		"images": []any{
			map[string]any{"below": "1.17", "image": "itzg/minecraft-server:java8@sha256:0123"},
			map[string]any{"image": "itzg/minecraft-server:java21@sha256:0123"},
		},
	}
}

// customTemplate has one neoforge catalog entry (no forge entry at all, so a
// forge pack can only run as a custom version) and the custom rule.
func customTemplate(name string) *unstructured.Unstructured {
	tmpl := modpackTestTemplate(name)
	versions, _, _ := unstructured.NestedSlice(tmpl.Object, "spec", "versions")
	_ = unstructured.SetNestedSlice(tmpl.Object, versions[:1], "spec", "versions") // the 1.21.1 neoforge default only
	_ = unstructured.SetNestedMap(tmpl.Object, customRule(), "spec", "customVersion")
	return tmpl
}

func customServer(name, tmpl, version, loader string) *unstructured.Unstructured {
	gs := serverWithVersion("gameplane-games", name, tmpl, "")
	unstructured.RemoveNestedField(gs.Object, "spec", "version")
	if version != "" || loader != "" {
		_ = unstructured.SetNestedMap(gs.Object, map[string]any{"version": version, "loader": loader}, "spec", "customVersion")
	}
	return gs
}

func messageID(err error) string {
	var m *httperr.Message
	if errors.As(err, &m) {
		return m.ID
	}
	return ""
}

func TestValidateCustomVersion(t *testing.T) {
	unsafe := customTemplate("unsafe")
	_ = unstructured.SetNestedField(unsafe.Object, "CF_API_KEY", "spec", "customVersion", "versionEnv")
	k := fakeKubeClient(customTemplate("minecraft"), newTemplateObj("plain", nil, nil), unsafe)
	cases := []struct {
		name    string
		desired *unstructured.Unstructured
		live    *unstructured.Unstructured
		want    string // message id, "" for accepted
	}{
		{name: "no custom version", desired: serverWithVersion("gameplane-games", "a", "minecraft", "1.21.1-neoforge")},
		{name: "accepted", desired: customServer("a", "minecraft", "1.7.10", "forge")},
		{name: "both set", desired: func() *unstructured.Unstructured {
			gs := customServer("a", "minecraft", "1.7.10", "forge")
			_ = unstructured.SetNestedField(gs.Object, "1.21.1-neoforge", "spec", "version")
			return gs
		}(), want: "server.custom_version.both_set"},
		{name: "pattern refuses", desired: customServer("a", "minecraft", "1.7.10b", "forge"), want: "server.custom_version.invalid"},
		{name: "loader not offered", desired: customServer("a", "minecraft", "1.7.10", "paper"), want: "server.custom_version.unknown_loader"},
		{name: "template has no rule", desired: customServer("a", "plain", "1.7.10", "forge"), want: "server.custom_version.not_supported"},
		{name: "template missing", desired: customServer("a", "gone", "1.7.10", "forge"), want: "server.custom_version.not_supported"},
		{name: "unchanged selection is not checked again", desired: customServer("a", "plain", "1.7.10", "forge"),
			live: customServer("a", "plain", "1.7.10", "forge")},
		{name: "changed selection with same template", desired: customServer("a", "minecraft", "1.12.2", "forge"),
			live: customServer("a", "minecraft", "1.7.10", "forge")},
		{name: "changed template needs its own rule", desired: customServer("a", "plain", "1.7.10", "forge"),
			live: customServer("a", "minecraft", "1.7.10", "forge"), want: "server.custom_version.not_supported"},
		{name: "provider credential as destination", desired: customServer("a", "unsafe", "1.7.10", "forge"), want: "server.custom_version.not_supported"},
		{name: "malformed custom object", desired: func() *unstructured.Unstructured {
			gs := customServer("a", "minecraft", "1.7.10", "forge")
			_ = unstructured.SetNestedField(gs.Object, "other", "spec", "customVersion", "image")
			return gs
		}(), want: "server.custom_version.invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCustomVersion(t.Context(), k, tc.desired, tc.live)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want accepted", err)
				}
				return
			}
			if got := messageID(err); got != tc.want {
				t.Fatalf("err = %v (%q), want %s", err, got, tc.want)
			}
		})
	}
}

func TestValidateCustomVersion_NoImage(t *testing.T) {
	tmpl := customTemplate("minecraft")
	_ = unstructured.SetNestedField(tmpl.Object, `^.+$`, "spec", "customVersion", "pattern")
	k := fakeKubeClient(tmpl)
	err := validateCustomVersion(t.Context(), k, customServer("a", "minecraft", "latest", "forge"), nil)
	if got := messageID(err); got != "server.custom_version.no_image" {
		t.Fatalf("err = %v, want server.custom_version.no_image", err)
	}
}

func TestServerVersionEntry_Custom(t *testing.T) {
	tmpl := customTemplate("minecraft")
	e := serverVersionEntry(tmpl, customServer("a", "minecraft", "1.7.10", "forge"))
	if e["id"] != "1.7.10+forge" || e["displayName"] != "1.7.10 · Forge" || e["loader"] != "forge" || e["gameVersion"] != "1.7.10" ||
		e["image"] != "itzg/minecraft-server:java8@sha256:0123" || !isCustomEntry(e) {
		t.Errorf("entry = %+v", e)
	}
	// A selection the rule refuses keeps its loader and game version, no image.
	e = serverVersionEntry(tmpl, customServer("a", "minecraft", "1.7.10", "paper"))
	if e["loader"] != "paper" || e["gameVersion"] != "1.7.10" || e["image"] != nil {
		t.Errorf("refused entry = %+v", e)
	}
	// A catalog server keeps its catalog entry.
	if e := serverVersionEntry(tmpl, serverWithVersion("gameplane-games", "a", "minecraft", "1.21.1-neoforge")); e["id"] != "1.21.1-neoforge" {
		t.Errorf("catalog entry = %+v", e)
	}
}

func TestMatchServerVersions_CustomTarget(t *testing.T) {
	tmpl := customTemplate("minecraft")
	cases := []struct {
		name       string
		in         registry.Version
		dropped    bool
		wantSrv    string
		wantName   string
		wantCustom *registry.CustomVersion
	}{
		{name: "a catalog entry that fits wins", in: registry.Version{ID: "nf", Loaders: []string{"neoforge"}, GameVersions: []string{"1.21.1"}},
			wantSrv: "1.21.1-neoforge", wantName: "1.21.1 NeoForge"},
		{name: "no catalog entry: runs as a custom version", in: registry.Version{ID: "old", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}},
			wantName: "1.7.10 · Forge", wantCustom: &registry.CustomVersion{Version: "1.7.10", Loader: "forge"}},
		{name: "first game version the rule accepts", in: registry.Version{ID: "multi", Loaders: []string{"Fabric"}, GameVersions: []string{"Fabric", "1.12.2", "1.12.1"}},
			wantName: "1.12.2 · Fabric", wantCustom: &registry.CustomVersion{Version: "1.12.2", Loader: "fabric"}},
		{name: "loader the rule does not offer is dropped", in: registry.Version{ID: "q", Loaders: []string{"quilt"}, GameVersions: []string{"1.7.10"}}, dropped: true},
		{name: "version the rule refuses is dropped", in: registry.Version{ID: "snap", Loaders: []string{"forge"}, GameVersions: []string{"24w14a"}}, dropped: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := matchServerVersions(tmpl, "", []registry.Version{tc.in})
			if tc.dropped {
				if len(got) != 0 {
					t.Fatalf("kept %+v, want it dropped", got)
				}
				return
			}
			if len(got) != 1 || got[0].ServerVersion != tc.wantSrv || got[0].ServerVersionName != tc.wantName {
				t.Fatalf("got %+v, want %s named %q", got, tc.wantSrv, tc.wantName)
			}
			if (got[0].CustomVersion == nil) != (tc.wantCustom == nil) || (tc.wantCustom != nil && *got[0].CustomVersion != *tc.wantCustom) {
				t.Errorf("customVersion = %+v, want %+v", got[0].CustomVersion, tc.wantCustom)
			}
		})
	}
	// A custom target carries customVersion instead of serverVersion
	// (contracts/api.md), so wantSrv is empty on those rows.
	// Without a rule the same pack version is dropped.
	plain := customTemplate("minecraft")
	unstructured.RemoveNestedField(plain.Object, "spec", "customVersion")
	if got := matchServerVersions(plain, "", []registry.Version{{ID: "old", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}}}); len(got) != 0 {
		t.Errorf("kept %+v without a rule", got)
	}
}

func customInstallFixture(server *unstructured.Unstructured, versions []registry.Version) (*kube.Client, *versionsProvider) {
	return fakeKubeClient(customTemplate("minecraft"), server), &versionsProvider{versions: versions}
}

func serverSpec(t *testing.T, k *kube.Client) map[string]any {
	t.Helper()
	gs, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace("gameplane-games").Get(t.Context(), "alpha", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	spec, _, _ := unstructured.NestedMap(gs.Object, "spec")
	return spec
}

func TestInstallModpack_CustomVersionWritesSelectionAndPack(t *testing.T) {
	k, fp := customInstallFixture(serverWithVersion("gameplane-games", "alpha", "minecraft", "1.21.1-neoforge"),
		[]registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}}})
	mount := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "modrinth", "project": "pack", "version": "pack-forge",
		"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"},
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if fp.gotFilter.Loader != "forge" || fp.gotFilter.GameVersion != "1.7.10" || fp.gotFilter.ProjectType != "modpack" {
		t.Errorf("provider checked with %+v, want forge/1.7.10 modpack", fp.gotFilter)
	}
	spec := serverSpec(t, k)
	cv, _ := spec["customVersion"].(map[string]any)
	if cv["version"] != "1.7.10" || cv["loader"] != "forge" {
		t.Errorf("spec.customVersion = %+v, want 1.7.10/forge", spec["customVersion"])
	}
	if _, has := spec["version"]; has {
		t.Errorf("spec.version = %v, want removed", spec["version"])
	}
	if _, has := spec["modpack"]; !has {
		t.Error("spec.modpack not written")
	}
}

func TestInstallModpack_CatalogSwitchRemovesCustomVersion(t *testing.T) {
	k, fp := customInstallFixture(customServer("alpha", "minecraft", "1.7.10", "forge"),
		[]registry.Version{{ID: "pack-nf", Loaders: []string{"neoforge"}, GameVersions: []string{"1.21.1"}}})
	mount := mountRegistryRouter(t, k, fakeSet{p: fp})

	rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", map[string]any{
		"provider": "modrinth", "project": "pack", "version": "pack-nf",
		"serverVersion": "1.21.1-neoforge",
	})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	spec := serverSpec(t, k)
	if spec["version"] != "1.21.1-neoforge" {
		t.Errorf("spec.version = %v, want 1.21.1-neoforge", spec["version"])
	}
	if _, has := spec["customVersion"]; has {
		t.Errorf("spec.customVersion = %v, want removed", spec["customVersion"])
	}
}

func TestInstallModpack_CustomVersionRejects(t *testing.T) {
	forgePack := []registry.Version{{ID: "pack-forge", Loaders: []string{"forge"}, GameVersions: []string{"1.7.10"}}}
	cases := []struct {
		name     string
		block    bool
		versions []registry.Version
		body     map[string]any
		status   int
		msgID    string
	}{
		{name: "both set", versions: forgePack, body: map[string]any{
			"provider": "modrinth", "project": "pack", "version": "pack-forge", "serverVersion": "1.21.1-neoforge",
			"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"}}, status: http.StatusBadRequest, msgID: "server.modpack.server_version_both_set"},
		{name: "blocked version edit", block: true, versions: forgePack, body: map[string]any{
			"provider": "modrinth", "project": "pack", "version": "pack-forge",
			"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"}}, status: http.StatusForbidden, msgID: "server.modpack.server_version_forbidden"},
		{name: "rule refuses the version", versions: forgePack, body: map[string]any{
			"provider": "modrinth", "project": "pack", "version": "pack-forge",
			"customVersion": map[string]any{"version": "24w14a", "loader": "forge"}}, status: http.StatusBadRequest, msgID: "server.modpack.server_version_mismatch"},
		{name: "pack has no such version for that loader", versions: nil, body: map[string]any{
			"provider": "modrinth", "project": "pack", "version": "pack-forge",
			"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"}}, status: http.StatusBadRequest, msgID: "server.modpack.server_version_mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, fp := customInstallFixture(serverWithVersion("gameplane-games", "alpha", "minecraft", "1.21.1-neoforge"), tc.versions)
			mount := packSwitchRouter(t, k, fp, tc.block)
			rr := modpackReq(t, mount, http.MethodPost, "/servers/alpha/modpack", tc.body)
			if tc.block && fp.calls != 0 {
				t.Fatalf("blocked selection reached provider %d times", fp.calls)
			}
			if rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.msgID) {
				t.Fatalf("got %d %s, want %d %s", rr.Code, rr.Body, tc.status, tc.msgID)
			}
			spec := serverSpec(t, k)
			if spec["version"] != "1.21.1-neoforge" || spec["customVersion"] != nil || spec["modpack"] != nil {
				t.Errorf("spec changed: %+v", spec)
			}
		})
	}
}
