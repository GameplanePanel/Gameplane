//go:build e2e

package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Enable extraction so the tests exercise the same archive guard as a
// deployed game, including rejection before publication.
func applyModsExtractTemplate(t *testing.T, tmplName string) {
	t.Helper()
	ctx := context.Background()
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E mods confinement busybox (" + tmplName + ")",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
			"capabilities": map[string]any{
				"mods": map[string]any{
					"path":    "mods",
					"extract": true,
					"install": map[string]any{
						"allowedHosts": []any{"raw.githubusercontent.com"},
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

func modArchiveServer(t *testing.T, name string) (*APIClient, string) {
	t.Helper()
	const ns = "gameplane-games"
	tmpl, gs := name+"-tmpl", name+"-gs"
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	cli := envInstance.APIClient(t, adminUsername, adminPassword)
	t.Cleanup(cli.Close)
	applyModsExtractTemplate(t, tmpl)
	applyBusyboxGameServer(t, ns, gs, tmpl)
	waitPVCBound(t, ns, gs+"-data", 90*time.Second)
	requireAgentReady(t, ns, gs)
	waitForMods(t, cli, gs)
	return cli, gs
}

func postModArchive(t *testing.T, cli *APIClient, gs, name string, data []byte, want int) []byte {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, cli.BaseURL+"/servers/"+gs+"/mods/upload", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Gameplane-CSRF", cli.CSRF)
	resp, err := cli.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("upload %s: got %d, want %d: %s (%v)", name, resp.StatusCode, want, raw, err)
	}
	return raw
}

func requireRejectedArchive(t *testing.T, cli *APIClient, gs, name string, data []byte) {
	t.Helper()
	postModArchive(t, cli, gs, name, data, http.StatusBadRequest)
	if mods := listServerMods(t, cli, gs); len(mods) != 0 {
		t.Fatalf("invalid archive published content: %+v", mods)
	}
	for _, entry := range listFiles(t, cli, gs, "/mods") {
		if entry.Name == name || entry.Name == strings.TrimSuffix(name, ".zip") ||
			strings.HasPrefix(entry.Name, ".ex-") || strings.HasPrefix(entry.Name, ".up-") {
			t.Fatalf("invalid archive left a partial file: %s", entry.Name)
		}
	}
}

// TestAPI_ModArchiveConfinement_PathTraversalRejected proves that the mod
// archive extraction confinement guard rejects path traversal entries
// (e.g., ../../../etc/passwd) that attempt to escape the sandbox.
func TestAPI_ModArchiveConfinement_PathTraversalRejected(t *testing.T) {
	t.Parallel()

	cli, gs := modArchiveServer(t, "e2e-mods-confinement-traverse")

	// Create a zip archive with a path traversal entry
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// Add a valid file first
	w, err := zw.Create("valid-mod.txt")
	if err != nil {
		t.Fatalf("create valid entry: %v", err)
	}
	if _, err := w.Write([]byte("valid content")); err != nil {
		t.Fatalf("write valid entry: %v", err)
	}
	// Add a traversal entry that tries to escape the sandbox
	w, err = zw.Create("../../../etc/passwd")
	if err != nil {
		t.Fatalf("create traversal entry: %v", err)
	}
	if _, err := w.Write([]byte("malicious content")); err != nil {
		t.Fatalf("write traversal entry: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	requireRejectedArchive(t, cli, gs, "malicious.zip", buf.Bytes())
}

// TestAPI_ModArchiveConfinement_SymlinkEscapeRejected proves that the mod
// archive extraction confinement guard rejects symlink entries that point
// outside the sandbox (e.g., symlinks to ../../../../etc/passwd).
func TestAPI_ModArchiveConfinement_SymlinkEscapeRejected(t *testing.T) {
	t.Parallel()

	cli, gs := modArchiveServer(t, "e2e-mods-confinement-symlink")

	// Create a zip archive with a symlink entry that escapes the sandbox.
	// ZIP format stores symlinks as regular files with a symlink flag bit and
	// the target as the file content. We'll create one manually.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Add a valid regular file
	w, err := zw.Create("valid-mod.txt")
	if err != nil {
		t.Fatalf("create valid entry: %v", err)
	}
	if _, err := w.Write([]byte("valid content")); err != nil {
		t.Fatalf("write valid entry: %v", err)
	}

	// Add a symlink entry: name is the link, content is the target.
	// We manually create the file header with the symlink bit set.
	h := &zip.FileHeader{
		Name:          "escape-link",
		Method:        zip.Store,
		ExternalAttrs: 0o120777 << 16, // Unix symlink permissions
	}
	w, err = zw.CreateHeader(h)
	if err != nil {
		t.Fatalf("create symlink header: %v", err)
	}
	// Write the symlink target (outside sandbox)
	if _, err := w.Write([]byte("../../../../etc/passwd")); err != nil {
		t.Fatalf("write symlink target: %v", err)
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	requireRejectedArchive(t, cli, gs, "symlink-escape.zip", buf.Bytes())
}

// TestAPI_ModArchiveConfinement_ValidArchiveExtracts proves that the mod
// archive extraction confinement guard accepts well-formed archives, including
// those with nested paths (e.g., subdir/nested.txt) that a too-strict guard
// might wrongly reject as potential escapes.
func TestAPI_ModArchiveConfinement_ValidArchiveExtracts(t *testing.T) {
	t.Parallel()

	cli, gs := modArchiveServer(t, "e2e-mods-confinement-valid")

	// Create a well-formed zip archive with valid files and optional subdirectory
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Add files that should extract successfully (including nested paths)
	files := map[string]string{
		"mod.txt":           "mod content",
		"subdir/nested.txt": "nested content",
		"data.bin":          "binary-like data",
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create entry %q: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write entry %q: %v", name, err)
		}
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	// Extraction loaders strip the archive extension from the folder name,
	// so "e2e-mod-confinement.zip" becomes "e2e-mod-confinement" when extracted
	// (agent/internal/mods/mods.go: archiveFolderName).
	uploadFilename := "e2e-mod-confinement.zip"
	installName := strings.TrimSuffix(uploadFilename, ".zip")

	body := postModArchive(t, cli, gs, uploadFilename, buf.Bytes(), http.StatusOK)
	postModArchive(t, cli, gs, uploadFilename, buf.Bytes(), http.StatusConflict)
	for name, expected := range files {
		if data, err := readDataFile(cli, gs, "/mods/"+installName+"/"+name); err != nil || data != expected {
			t.Fatalf("extracted %s = %q, want %q: %v", name, data, expected, err)
		}
	}

	// Parse the response to get the uploaded mod entry
	var uploaded modEntry
	if err := json.Unmarshal(body, &uploaded); err != nil {
		t.Fatalf("decode upload response: %v body=%q", err, string(body))
	}
	if uploaded.Name != installName {
		t.Fatalf("upload response name = %q, want %q", uploaded.Name, installName)
	}
	if uploaded.Meta == nil || uploaded.Meta.Provider != "upload" {
		t.Fatalf("upload response provider = %v, want upload", uploaded.Meta)
	}

	// Verify the listing shows the uploaded mod
	mods := listServerMods(t, cli, gs)
	found := false
	for _, m := range mods {
		if m.Name == installName {
			found = true
			if m.Meta == nil || m.Meta.Provider != "upload" {
				t.Fatalf("listed mod has unexpected meta: %+v", m.Meta)
			}
			if m.Size <= 0 {
				t.Fatalf("listed mod has zero size: %d", m.Size)
			}
			break
		}
	}
	if !found {
		t.Fatalf("uploaded mod not found in listing: %+v", mods)
	}

	// Cleanup: delete the mod to verify removal also respects confinement
	delResp, delBody, err := cli.Delete("/servers/" + gs + "/mods?name=" + installName)
	if err != nil {
		t.Fatalf("DELETE /mods: %v", err)
	}
	defer delResp.Body.Close()
	if delResp.StatusCode/100 != 2 {
		t.Fatalf("remove expected 2xx, got %d body=%q", delResp.StatusCode, string(delBody))
	}

	// Verify mod is removed from listing
	mods = listServerMods(t, cli, gs)
	for _, m := range mods {
		if m.Name == installName {
			t.Fatalf("mod still in listing after delete: %+v", m)
		}
	}
}
