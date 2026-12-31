//go:build e2e

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Each retired release key signed its successor's public key, up to the
// current one. The signatures are what docs/key-rotation.md checks.
func TestFeatureAccess_ReleaseKeyChain(t *testing.T) {
	t.Parallel()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "..", "signing", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return b
	}
	for _, link := range []struct{ name, signer, signed string }{
		{"ed25519_key_endorses_the_2026_07_key", "2026-07-24-cosign-legacy.pub", "2026-12-03-cosign-legacy.pub"},
		{"2026_07_key_endorses_the_current_key", "2026-12-03-cosign-legacy.pub", "cosign.pub"},
	} {
		t.Run(link.name, func(t *testing.T) {
			block, _ := pem.Decode(read(link.signer))
			if block == nil {
				t.Fatal("signer is not PEM")
			}
			key, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err != nil {
				t.Fatalf("parse signer: %v", err)
			}
			signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(read(link.signed + ".legacy-sig"))))
			if err != nil {
				t.Fatalf("decode signature: %v", err)
			}
			verify := func(data []byte) bool {
				switch k := key.(type) {
				case ed25519.PublicKey:
					return ed25519.Verify(k, data, signature)
				case *ecdsa.PublicKey:
					digest := sha256.Sum256(data)
					return ecdsa.VerifyASN1(k, digest[:], signature)
				default:
					t.Fatalf("unexpected key type %T", crypto.PublicKey(k))
					return false
				}
			}
			data := read(link.signed)
			if !verify(data) {
				t.Fatalf("%s did not sign %s", link.signer, link.signed)
			}
			if verify(append(data, '\n')) {
				t.Fatal("signature accepts altered data")
			}
		})
	}
}

// featureAccessThemeArchive packs one theme directory as tar.gz.
func featureAccessThemeArchive(t *testing.T, name string) []byte {
	t.Helper()
	preview, err := os.ReadFile(filepath.Join("..", "..", "themepkg", "testdata", "good", "previews", "dark.png"))
	if err != nil {
		t.Fatalf("theme preview: %v", err)
	}
	manifest := `apiVersion: gameplane.local/theme/v1
name: ` + name + `
version: 0.1.0
displayName: E2E HTTP Theme
author: Gameplane E2E
description: Served over https by the e2e suite.
tags: [e2e, dark]
license: MIT
changelog: |
  0.1.0: first release
tokens:
  dark:
    background: "#0b1220"
    foreground: "#e6edf7"
    surface: "#111a2e"
    surface-secondary: "#16213a"
    surface-tertiary: "#1c2946"
    overlay: "#0f172a"
    accent: "#38bdf8"
    accent-foreground: "#04121d"
    accent-soft: "#0c2a3d"
    accent-soft-foreground: "#a5e3ff"
    muted: "#8a9bb8"
    border: "#24324f"
    focus: "#38bdf8"
    link: "#7dd3fc"
`
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	archive := tar.NewWriter(gz)
	for file, data := range map[string][]byte{"theme.yaml": []byte(manifest), "previews/dark.png": preview} {
		header := &tar.Header{Name: name + "/" + file, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := archive.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestFeatureAccess_ThemeHTTPSource(t *testing.T) {
	t.Parallel()
	const theme = "fa-http-theme"
	admin := featureAdmin(t)
	featureAccessApply(t, "theme-server.yaml",
		map[string]string{"ARCHIVE": base64.StdEncoding.EncodeToString(featureAccessThemeArchive(t, theme))})
	featureAccessRollout(t, featureAccessSystemNS, "e2e-features-themes")
	source := featureAccessName("fa-http")
	featureAccessDelete(t, admin, "/themes/sources/"+source)
	checkedWorkloadRequest(t, admin, http.MethodPost, "/themes/sources", map[string]any{
		"name": source, "type": "http",
		"spec": map[string]any{"http": map[string]any{"url": "https://e2e-features-themes.gameplane-system.svc:8443/themes.tar.gz"}},
	}, http.StatusCreated)

	t.Run("http_source_lists_its_theme", func(t *testing.T) {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			// A refresh runs once, and the new Service may not answer yet.
			checkedWorkloadRequest(t, admin, http.MethodPost, "/themes/sources/"+source+"/refresh", nil, http.StatusAccepted)
			time.Sleep(3 * time.Second)
			raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/themes/catalog", nil, http.StatusOK)
			var catalog e2eThemeCatalog
			if err := json.Unmarshal(raw, &catalog); err != nil {
				return false, err.Error()
			}
			return slices.ContainsFunc(catalog.Themes, func(c e2eThemeCatalogItem) bool {
				return c.Source == source && c.Name == theme && c.Version == "0.1.0" && c.Status == "valid"
			}), "catalog: " + string(raw)
		})
	})
}
