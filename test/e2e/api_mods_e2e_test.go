//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// modDownloadURL is a small, stable, public file the agent can fetch through
// its SSRF guard (the guard requires a PUBLIC dialed IP, so an in-cluster
// fixture server can't stand in). raw.githubusercontent.com is already a
// hard dependency of CI (actions, images), and the file is this repo's own
// README pinned to the revision used by the upgrade and access review.
const modDownloadURL = "https://raw.githubusercontent.com/GameplanePanel/Gameplane/6d94bff6b879fc61b9fed28256e2ed4196c9b02a/README.md"
const modDownloadSHA256 = "a1f5dc9615caf873ca9bef6e85e7efc23c9a910cd9d14488712e326c1f3e448d"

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

func waitForMods(t *testing.T, cli *APIClient, gs string) {
	t.Helper()
	envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
		resp, body, err := cli.Get("/servers/" + gs + "/mods")
		if err != nil {
			return false, "GET /mods: " + err.Error()
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK, http.StatusText(resp.StatusCode) + " " + string(body)
	})
}

// Read only the last fixed diagnostic category. Never copy raw URLs,
// tokens or untrusted agent log messages into the workflow output.
func modInstallDiagnostic(t *testing.T, server string, started time.Time) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tail, limit, recent := int64(16), int64(16<<10), int64(15)
	pods := envInstance.K8s.CoreV1().Pods("gameplane-games")
	stream, err := pods.GetLogs(server+"-0", &corev1.PodLogOptions{
		Container: "agent", TailLines: &tail, LimitBytes: &limit, SinceSeconds: &recent,
	}).Stream(ctx)
	if err != nil {
		return "unavailable"
	}
	defer stream.Close()
	return readModFailure(io.LimitReader(stream, limit), started)
}

func readModFailure(r io.Reader, started time.Time) string {
	lines := bufio.NewScanner(r)
	last := "unreported"
	category := regexp.MustCompile(`^(upstream-[1-5][0-9]{2}|timeout|canceled|dns|tls|network|truncated|storage|unknown)$`)
	for lines.Scan() {
		var item struct {
			Time       time.Time
			Msg, Cause string
		}
		if json.Unmarshal(lines.Bytes(), &item) == nil && !item.Time.Before(started) && item.Msg == "mod install failed" && category.MatchString(item.Cause) {
			last = item.Cause
		}
	}
	if lines.Err() != nil {
		return "unavailable"
	}
	return last
}

// A test owns one server at a time. Only retry a positive case when its
// agent logged a transient public download failure during this attempt.
// The scoped API masks agent messages, so the 502 alone is never enough.
func installMod(t *testing.T, cli *APIClient, gs, label string, request map[string]any, want int) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		started := time.Now()
		res, body, err := cli.DoContext(t.Context(), http.MethodPost, "/servers/"+gs+"/mods/install", request)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode == want {
			return
		}
		var cause string
		if res.StatusCode == http.StatusBadGateway {
			cause = modInstallDiagnostic(t, gs, started)
			t.Logf("agent install failure category: %s", cause)
		}
		if !retryFixtureDownload(attempt, want, res.StatusCode, cause) {
			t.Fatalf("install %s: got %d, want %d: %s", label, res.StatusCode, want, body)
		}
		t.Logf("mod download failed (attempt %d/4), trying again", attempt)
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-time.After(time.Duration(attempt*5) * time.Second):
		}
	}
}

func retryFixtureDownload(attempt, want, status int, cause string) bool {
	if attempt >= 4 || want != http.StatusOK || status != http.StatusBadGateway {
		return false
	}
	switch cause {
	case "dns", "network", "truncated", "timeout", "upstream-502", "upstream-503", "upstream-504":
		return true
	}
	return false
}

func TestAPI_ModManifestInstallUpgrade_RetryConditions(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const logs = `{"time":"2026-01-02T03:04:04Z","msg":"mod install failed","cause":"upstream-503"}
{"time":"2026-01-02T03:04:05Z","msg":"another event","cause":"network"}
{"time":"2026-01-02T03:04:06Z","msg":"mod install failed","cause":"private address"}`
	if got := readModFailure(strings.NewReader(logs), start); got != "unreported" {
		t.Fatalf("accepted stale or unrelated failure %q", got)
	}
	fresh := logs + "\n" + `{"time":"2026-01-02T03:04:07Z","msg":"mod install failed","cause":"upstream-503"}`
	cause := readModFailure(strings.NewReader(fresh), start)
	if cause != "upstream-503" || !retryFixtureDownload(3, 200, 502, cause) {
		t.Fatalf("missed the current upstream failure %q", cause)
	}
	if retryFixtureDownload(4, 200, 502, cause) || retryFixtureDownload(1, 409, 502, cause) || retryFixtureDownload(1, 200, 403, cause) {
		t.Fatal("attempt cap, negative case or permission failure retried")
	}
	for _, other := range []string{"", "unknown", "unavailable", "unreported", "storage", "canceled", "tls", "upstream-404", "upstream-429"} {
		if retryFixtureDownload(1, 200, 502, other) {
			t.Errorf("retried %q", other)
		}
	}
}

// A direct URL has no catalog identity. The same download with forged
// metadata must fail before any file or manifest entry is published.
func checkDirectModInstall(t *testing.T, cli *APIClient, gs, dir, name string, reject int) {
	t.Helper()
	request := map[string]any{
		"url": modDownloadURL, "name": name,
		"meta": map[string]string{"provider": "custom", "projectId": "unverified", "versionId": "v1"},
	}
	post := func(want int) {
		t.Helper()
		installMod(t, cli, gs, name, request, want)
	}
	post(reject)
	for _, m := range listServerMods(t, cli, gs) {
		if m.Name == name {
			t.Fatal("unverified provider claim installed a file")
		}
	}
	delete(request, "meta")
	post(http.StatusOK)
	post(http.StatusConflict)
	data, err := readDataFile(cli, gs, "/"+dir+"/"+name)
	if err != nil || !strings.HasPrefix(data, "# Gameplane") {
		t.Fatalf("missing direct install: %v", err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(data))); got != modDownloadSHA256 {
		t.Fatalf("direct install %s: got %d bytes with SHA-256 %s, want %s", name, len(data), got, modDownloadSHA256)
	}
	for _, m := range listServerMods(t, cli, gs) {
		if m.Name == name {
			if m.Size != int64(len(data)) || m.Meta != nil {
				t.Fatalf("direct installation gained metadata or lost content: %+v", m)
			}
			return
		}
	}
	t.Fatalf("direct install %s missing from the mod list", name)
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

	waitForMods(t, cli, gs)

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
		installMod(t, cli, gs, a.id, map[string]any{
			"url": a.url, "replaces": replaces,
			"meta": map[string]any{"provider": "modrinth", "projectId": project, "versionId": a.id},
		}, want)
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

	checkDirectModInstall(t, cli, gs, "mods", "direct-e2e.bin", http.StatusBadRequest)
}
