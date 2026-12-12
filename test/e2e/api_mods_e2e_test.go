//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// modDownloadURL is a small, stable, public file the agent can fetch through
// its SSRF guard (the guard requires a PUBLIC dialed IP, so an in-cluster
// fixture server can't stand in). raw.githubusercontent.com is already a
// hard dependency of CI (actions, images), and the file is this repo's own
// README (~25 KB, well under the 16 MB mods limit).
const modDownloadURL = "https://raw.githubusercontent.com/GameplanePanel/Gameplane/main/README.md"

// applyModsTemplate is applyBusyboxTemplate plus a mods capability: a plain
// "mods" directory with URL installs allowed from GitHub raw. No extension
// filter — the e2e "mod" is an arbitrary small file.
func applyModsTemplate(t *testing.T, tmplName string) {
	t.Helper()
	ctx := context.Background()
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E mods busybox (" + tmplName + ")",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
			"capabilities": map[string]any{
				"mods": map[string]any{
					"path":     "mods",
					"registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth"}}},
					"install": map[string]any{
						"allowedHosts": []any{"raw.githubusercontent.com", "cdn.modrinth.com"},
						"maxSizeMB":    int64(16),
					},
				},
			},
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).
		Create(ctx, tmpl, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create template %s: %v", tmplName, err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).
			Delete(context.Background(), tmplName, metav1.DeleteOptions{})
	})
}

// modEntry mirrors the agent's mod listing (agent/internal/mods.Mod).
type modEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Meta *struct {
		Provider      string `json:"provider"`
		ProjectID     string `json:"projectId"`
		VersionID     string `json:"versionId"`
		VersionNumber string `json:"versionNumber"`
		SourceURL     string `json:"sourceUrl"`
		InstalledAt   string `json:"installedAt"`
	} `json:"meta"`
}

func listServerMods(t *testing.T, cli *APIClient, gs string) []modEntry {
	t.Helper()
	resp, body, err := cli.Get("/servers/" + gs + "/mods")
	if err != nil {
		t.Fatalf("GET /mods: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/mods expected 200, got %d body=%q", resp.StatusCode, string(body))
	}
	var mods []modEntry
	if err := json.Unmarshal(body, &mods); err != nil {
		t.Fatalf("decode /mods: %v body=%q", err, string(body))
	}
	return mods
}

// TestAPI_ModManifestInstallUpgrade proves the mod install manifest
// round-trips through the whole stack: dashboard-shaped install requests
// with registry metadata land in the agent's per-volume manifest, listings
// echo the metadata back, `replaces` performs an in-place upgrade (new file
// in, old file + manifest entry out), and remove prunes the entry.
func TestAPI_ModManifestInstallUpgrade(t *testing.T) {
	t.Parallel()

	ns := "gameplane-games"
	tmpl := "e2e-mods-manifest-tmpl"
	gs := "e2e-mods-manifest-gs"

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	cli := envInstance.APIClient(t, adminUsername, adminPassword)
	defer cli.Close()

	applyModsTemplate(t, tmpl)
	applyBusyboxGameServer(t, ns, gs, tmpl)
	waitPVCBound(t, ns, gs+"-data", 90*time.Second)
	requireAgentReady(t, ns, gs)

	// The mods list is the cheapest mods-capable readiness signal.
	envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
		resp, body, err := cli.Get("/servers/" + gs + "/mods")
		if err != nil {
			return false, "GET /mods: " + err.Error()
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false, "status=" + http.StatusText(resp.StatusCode) + " body=" + string(body)
		}
		return true, ""
	})

	const project = "mOgUt4GM" // Mod Menu
	base := "/servers/" + gs + "/mods"
	resp, body, err := cli.Get(base + "/registry/projects/" + project + "/versions?provider=modrinth")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var versions []struct {
		ID    string
		Files []struct {
			Filename, DownloadURL string
			Primary               bool
			Size                  int64
		}
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &versions) != nil {
		t.Fatalf("catalog versions: %d", resp.StatusCode)
	}
	type artifact struct{ id, name, url string }
	var selected []artifact
	for _, v := range versions {
		for _, f := range v.Files {
			if f.Primary && f.Size > 0 && f.Size < 16<<20 && (len(selected) == 0 || selected[0].name != f.Filename) {
				selected = append(selected, artifact{v.ID, f.Filename, f.DownloadURL})
				break
			}
		}
		if len(selected) == 2 {
			break
		}
	}
	if len(selected) != 2 {
		t.Fatal("expected two distinct public Mod Menu releases")
	}
	newer, older := selected[0], selected[1]
	post := func(a artifact, replaces string, want int) {
		t.Helper()
		res, data, err := cli.Post(base+"/install", map[string]any{"url": a.url, "replaces": replaces, "meta": map[string]any{"provider": "modrinth", "projectId": project, "versionId": a.id}})
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("catalog install %s: %d, %s", a.id, res.StatusCode, data)
		}
	}
	post(artifact{older.id, older.name, modDownloadURL}, "", http.StatusBadRequest)
	if mods := listServerMods(t, cli, gs); len(mods) != 0 {
		t.Fatal("unapproved artifact installed")
	}
	post(older, "", http.StatusOK)
	mods := listServerMods(t, cli, gs)
	if len(mods) != 1 || mods[0].Name != older.name || mods[0].Meta == nil || mods[0].Meta.ProjectID != project || mods[0].Meta.VersionID != older.id || mods[0].Meta.SourceURL != "" || mods[0].Meta.InstalledAt == "" {
		t.Fatalf("installed metadata = %+v", mods)
	}
	post(newer, older.name, http.StatusOK)
	mods = listServerMods(t, cli, gs)
	if len(mods) != 1 || mods[0].Name != newer.name || mods[0].Meta == nil || mods[0].Meta.VersionID != newer.id {
		t.Fatalf("updated metadata = %+v", mods)
	}

	// Remove prunes both the file and its manifest entry.
	delResp, delBody, err := cli.Delete("/servers/" + gs + "/mods?name=" + url.QueryEscape(newer.name))
	if err != nil {
		t.Fatalf("DELETE /mods: %v", err)
	}
	defer delResp.Body.Close()
	if delResp.StatusCode/100 != 2 {
		t.Fatalf("remove expected 2xx, got %d body=%q", delResp.StatusCode, string(delBody))
	}
	if mods = listServerMods(t, cli, gs); len(mods) != 0 {
		t.Fatalf("mods after remove = %+v, want empty", mods)
	}
}
