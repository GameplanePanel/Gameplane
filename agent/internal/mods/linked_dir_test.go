package mods

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
)

const linkedDirMessage = "the mods folder is a link or not a folder"

// emptyOutside asserts the folder outside the data root holds nothing.
func emptyOutside(t *testing.T, outside string) {
	t.Helper()
	ents, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Fatalf("outside folder holds %d entries, want none", len(ents))
	}
}

// All three routes refuse a mods folder that is a link to a folder outside
// the data root, and nothing is written there.
func TestModsRoutesRefuseLinkedModsDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "mods")); err != nil {
		t.Fatal(err)
	}
	srv := newSrv(t, root, modsSpec("mods", &caps.ModInstall{AllowedHosts: []string{"example.com"}}))

	status, body := postUpload(t, srv, "file", "evil.jar", []byte("JARDATA"))
	if status != http.StatusBadRequest || !strings.Contains(string(body), linkedDirMessage) {
		t.Fatalf("upload: status=%d body=%q, want 400 %q", status, body, linkedDirMessage)
	}
	status, body = do(t, srv, http.MethodGet, "/mods", nil)
	if status != http.StatusBadRequest || !strings.Contains(string(body), linkedDirMessage) {
		t.Fatalf("list: status=%d body=%q, want 400 %q", status, body, linkedDirMessage)
	}
	status, body = do(t, srv, http.MethodPost, "/mods/install", map[string]string{"url": "https://example.com/x.jar"})
	if status != http.StatusBadRequest || !strings.Contains(string(body), linkedDirMessage) {
		t.Fatalf("install: status=%d body=%q, want 400 %q", status, body, linkedDirMessage)
	}
	emptyOutside(t, outside)
}

// A link on the way to the mods folder is refused the same way.
func TestModsRoutesRefuseLinkedAncestor(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Mkdir(filepath.Join(outside, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "game")); err != nil {
		t.Fatal(err)
	}
	srv := newSrv(t, root, modsSpec("game/mods", nil))

	status, body := postUpload(t, srv, "file", "evil.jar", []byte("JARDATA"))
	if status != http.StatusBadRequest || !strings.Contains(string(body), linkedDirMessage) {
		t.Fatalf("upload: status=%d body=%q, want 400 %q", status, body, linkedDirMessage)
	}
	status, _ = do(t, srv, http.MethodGet, "/mods", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("list: status=%d, want 400", status)
	}
	ents, err := os.ReadDir(filepath.Join(outside, "mods"))
	if err != nil || len(ents) != 0 {
		t.Fatalf("outside mods folder: %d entries err=%v, want empty", len(ents), err)
	}
}

// A mods folder path that is a plain file is refused too.
func TestModsRoutesRefuseModsDirThatIsAFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "mods"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newSrv(t, root, modsSpec("mods", nil))
	status, _ := postUpload(t, srv, "file", "a.jar", []byte("JARDATA"))
	if status != http.StatusBadRequest {
		t.Fatalf("upload: status=%d, want 400", status)
	}
}

// A missing mods folder, plain or nested, is fine: the upload creates it.
func TestModsUploadCreatesMissingPlainDir(t *testing.T) {
	for _, dir := range []string{"mods", "game/mods"} {
		root := t.TempDir()
		srv := newSrv(t, root, modsSpec(dir, nil))
		status, body := do(t, srv, http.MethodGet, "/mods", nil)
		if status != http.StatusOK {
			t.Fatalf("%s list: status=%d body=%q, want 200", dir, status, body)
		}
		status, body = postUpload(t, srv, "file", "ok.jar", []byte("JARDATA"))
		if status != http.StatusOK {
			t.Fatalf("%s upload: status=%d body=%q, want 200", dir, status, body)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dir), "ok.jar"))
		if err != nil || string(data) != "JARDATA" {
			t.Fatalf("%s: file %q err=%v", dir, data, err)
		}
	}
}
