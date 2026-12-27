package mods

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/target"
)

func TestScopedInstallProtectsExistingContentAndProject(t *testing.T) {
	root := t.TempDir()
	h := newHandler(root, &caps.Mods{Path: "mods", Install: &caps.ModInstall{AllowedHosts: []string{"example.com"}, MaxSizeMB: 1}})
	h.client = mockHTTPClient("approved contents")
	router := chi.NewRouter()
	router.Route("/v1/targets/{uid}", func(r chi.Router) {
		r.Use(target.Guard("current"))
		h.mount(r)
	})
	run := func(intent, name, replaces, project string) int {
		t.Helper()
		body := installReq{Intent: intent, Name: name, Replaces: replaces, URL: "https://example.com/file.jar"}
		if project != "" {
			body.Meta = &ModMeta{Provider: "source", ProjectID: project}
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/targets/current/scoped/mods/install", bytes.NewReader(raw))
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res.Code
	}
	if got := run("", "one.jar", "", ""); got != http.StatusBadRequest {
		t.Fatalf("missing scoped install intent: %d", got)
	}
	if got := run("install", "one.jar", "", "p"); got != http.StatusOK {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(root, "mods", "other.jar"), []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][4]string{{"url", "other.jar", "", ""}, {"update", "two.jar", "one.jar", "another"}, {"update", "other.jar", "one.jar", "p"}} {
		if got := run(tc[0], tc[1], tc[2], tc[3]); got < 400 {
			t.Fatalf("overlapping install %+v = %d", tc, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "mods", "other.jar"))
	if err != nil || string(data) != "unrelated" {
		t.Fatalf("unrelated file changed: %q, %v", data, err)
	}
	if got := run("update", "two.jar", "one.jar", "p"); got != http.StatusOK {
		t.Fatal(got)
	}
	manifest := loadManifest(h.dir)
	if manifest.Mods["two.jar"] == nil || manifest.Mods["two.jar"].ProjectID != "p" || manifest.Mods["one.jar"] != nil {
		t.Fatalf("wrong installed project: %+v", manifest.Mods)
	}
}
