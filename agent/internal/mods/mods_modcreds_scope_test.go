package mods

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// The install request chooses both the provider and the URL, so the portal
// credentials must go to mod download links only.
func TestInjectModCreds_OnlyPortalDownloadLinks(t *testing.T) {
	dir := t.TempDir()
	creds := filepath.Join(dir, "factorio")
	if err := os.MkdirAll(creds, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for name, value := range map[string]string{"username": "testuser", "token": "testtoken"} {
		if err := os.WriteFile(filepath.Join(creds, name), []byte(value), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	old := modPortalPath
	modPortalPath = dir
	t.Cleanup(func() { modPortalPath = old })

	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"download link", "https://mods.factorio.com/download/flib/5a5f1ae6adcc441024d72a08", true},
		{"mod name with a space", "https://mods.factorio.com/download/Squeak%20Through/5a5f1ae6adcc441024d72a08", true},
		{"upper-case host", "https://MODS.factorio.com/download/flib/5a5f1ae6adcc441024d72a08", true},
		{"plain http", "http://mods.factorio.com/download/flib/5a5f1ae6adcc441024d72a08", false},
		{"other port", "https://mods.factorio.com:8443/download/flib/5a5f1ae6adcc441024d72a08", false},
		{"other factorio.com host", "https://forums.factorio.com/search.php?keywords=x", false},
		{"download path on another host", "https://forums.factorio.com/download/flib/5a5f1ae6adcc441024d72a08", false},
		{"look-alike host", "https://mods.factorio.com.evil.example/download/flib/5a5f", false},
		{"other portal page", "https://mods.factorio.com/search?query=x", false},
		{"dot segment", "https://mods.factorio.com/download/../5a5f", false},
		{"encoded dot segment", "https://mods.factorio.com/download/%2e%2e/5a5f", false},
		{"encoded slash", "https://mods.factorio.com/download/..%2f..%2fsearch/5a5f", false},
		{"release id is not a hash", "https://mods.factorio.com/download/flib/search", false},
		{"extra segment", "https://mods.factorio.com/download/flib/5a5f/search", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := injectModCreds(tt.url, "factorio")
			if !tt.want {
				if got != tt.url {
					t.Fatalf("injectModCreds() = %q, want the URL unchanged", got)
				}
				return
			}
			u, err := url.Parse(got)
			if err != nil {
				t.Fatalf("parse %q: %v", got, err)
			}
			if u.Query().Get("username") != "testuser" || u.Query().Get("token") != "testtoken" {
				t.Fatalf("injectModCreds() = %q, want the credentials added", got)
			}
		})
	}
}
