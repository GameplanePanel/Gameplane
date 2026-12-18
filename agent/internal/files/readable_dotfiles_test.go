package files

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestReadAllowsPackManifestDotfiles(t *testing.T) {
	srvURL, root := newServer(t)
	for _, name := range []string{".modrinth-modpack-manifest.json", ".curseforge-manifest.json"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(`{"versionId":"v1"}`), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		for _, p := range []string{name, "/" + name} {
			resp := get(t, srvURL, "/files/read", url.Values{"path": {p}})
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(body) != `{"versionId":"v1"}` {
				t.Fatalf("read %q = %d %q", p, resp.StatusCode, body)
			}
		}
	}
}

func TestReadRejectsReservedNames(t *testing.T) {
	srvURL, root := newServer(t)
	if err := os.WriteFile(filepath.Join(root, ".gameplane-mods.json"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".upload-1"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", ".gameplane-x"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write nested: %v", err)
	}
	for _, p := range []string{".gameplane-mods.json", ".upload-1", "sub/.gameplane-x", "/.curseforge-manifest.json/../.env"} {
		resp := get(t, srvURL, "/files/read", url.Values{"path": {p}})
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("read %q = %d, want 400", p, resp.StatusCode)
		}
	}
}

// Every reserved prefix is refused as a path component; near misses (a plain
// dotfile that only starts like a prefix) are not.
func TestReservedPrefixesTable(t *testing.T) {
	h := &handler{root: resolvedTempDir(t)}
	for _, p := range reservedPrefixes {
		if !reservedName(p + "x") {
			t.Errorf("reservedName(%q) = false, want true", p+"x")
		}
		for _, path := range []string{p + "x", "sub/" + p + "x", "/" + p + "x/file"} {
			if _, err := h.resolve(path); !errors.Is(err, errDotfile) {
				t.Errorf("resolve(%q) = %v, want errDotfile", path, err)
			}
		}
	}
	for _, name := range []string{"gameplane", ".gamepla", ".uploads", ".upload", ".write", ".writes", ".env", "x.gameplane", ".gameplan", ""} {
		if reservedName(name) {
			t.Errorf("reservedName(%q) = true, want false", name)
		}
	}
	for _, path := range []string{".uploads", ".gamepla", "gameplane/x"} {
		if _, err := h.resolve(path); err != nil {
			t.Errorf("resolve(%q) = %v, want ok", path, err)
		}
	}
}

func TestReadServesPlainDotfiles(t *testing.T) {
	srvURL, root := newServer(t)
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("plain"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp := get(t, srvURL, "/files/read", url.Values{"path": {".env"}})
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "plain" {
		t.Fatalf("read .env = %d %q, want 200 plain", resp.StatusCode, body)
	}
}

func TestReadManifestDotfileSymlinkNotFollowed(t *testing.T) {
	srvURL, root := newServer(t)
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".curseforge-manifest.json")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	resp := get(t, srvURL, "/files/read", url.Values{"path": {".curseforge-manifest.json"}})
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK || string(body) == "secret" {
		t.Fatalf("symlinked manifest served: %d %q", resp.StatusCode, body)
	}
}

func TestManifestDotfilesNotWritableOrDeletable(t *testing.T) {
	srvURL, root := newServer(t)
	name := ".gameplane-mods.json"
	if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, srvURL+"/files/delete?path="+name, nil)
	if err != nil {
		t.Fatalf("req: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete = %d, want 400", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(root, name)); err != nil {
		t.Fatalf("manifest removed: %v", err)
	}
}

// The pack manifests are ordinary dotfiles now: deletable like any file.
func TestPackManifestDotfilesAreDeletable(t *testing.T) {
	srvURL, root := newServer(t)
	name := ".curseforge-manifest.json"
	if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, srvURL+"/files/delete?path="+name, nil)
	if err != nil {
		t.Fatalf("req: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
		t.Fatalf("manifest still present: %v", err)
	}
}
