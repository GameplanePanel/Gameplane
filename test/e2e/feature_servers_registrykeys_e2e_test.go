//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func featureServersUploadMod(t *testing.T, cli *APIClient, server, file string) {
	t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("file", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("uploaded by hand")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	status, body := featureServersRaw(t, cli, "/servers/"+server+"/mods/upload", writer.FormDataContentType(), form.Bytes())
	if status/100 != 2 {
		t.Fatalf("upload mod: %d %s", status, body)
	}
}

// featureServersKeySecrets lists the Secrets holding one provider's key.
func featureServersKeySecrets(t *testing.T, ns, provider string) []corev1.Secret {
	t.Helper()
	list, err := envInstance.K8s.CoreV1().Secrets(ns).List(t.Context(),
		metav1.ListOptions{FieldSelector: "metadata.name=gameplane-modreg-" + provider})
	if err != nil {
		t.Fatalf("list key Secrets: %v", err)
	}
	return list.Items
}

// The registry keys are global, so the refusals and the key changes run in
// one test, in order.
func TestFeatureServers_KeyedRegistries(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersModsGame(t, admin, []any{
		map[string]any{"provider": "curseforge", "curseforgeGameID": int64(432)},
		map[string]any{"provider": "steam", "steamAppID": int64(4000)},
		map[string]any{"provider": "nexus", "community": "valheim"},
	}, "example.com")
	providers := []string{"curseforge", "steam", "nexus"}
	available := func() map[string]bool {
		var list []struct {
			Provider  string `json:"provider"`
			Available bool   `json:"available"`
		}
		featureServersGet(t, admin, "/servers/"+name+"/mods/registry/providers", &list)
		out := map[string]bool{}
		for _, p := range list {
			out[p.Provider] = p.Available
		}
		return out
	}
	secretPath := func(provider string) string { return "/admin/registries/" + provider + "/secret" }
	unconfigured := func(t *testing.T) {
		t.Helper()
		got := available()
		for _, provider := range providers {
			if on, listed := got[provider]; !listed || on {
				t.Errorf("%s without a key: listed=%v available=%v", provider, listed, on)
			}
			status, body := featureServersDo(t, admin, http.MethodGet,
				"/servers/"+name+"/mods/registry/search?q=a&provider="+provider, nil)
			if status != http.StatusNotImplemented {
				t.Errorf("%s search without a key: %d %s, want 501", provider, status, body)
			}
		}
	}

	if !t.Run("without a key CurseForge, Steam Workshop and Nexus are not configured", unconfigured) {
		return
	}

	t.Run("keys are stored, replaced and removed", func(t *testing.T) {
		for _, provider := range providers {
			t.Cleanup(func() {
				if resp, _, err := admin.Delete(secretPath(provider)); err == nil {
					_ = resp.Body.Close()
				}
			})
			for _, key := range []string{"e2e-not-a-real-key-1", "e2e-not-a-real-key-2"} {
				checkedWorkloadRequest(t, admin, http.MethodPut, secretPath(provider), map[string]any{"apiKey": key}, http.StatusOK)
				secrets := featureServersKeySecrets(t, "", provider)
				if len(secrets) != 1 || string(secrets[0].Data["apiKey"]) != key {
					t.Fatalf("%s: %d Secrets, want one holding the new key", provider, len(secrets))
				}
			}
			envInstance.Eventually(t, time.Minute, func() (bool, string) {
				got := available()
				return got[provider], fmt.Sprintf("%v", got)
			})
			checkedWorkloadRequest(t, admin, http.MethodDelete, secretPath(provider), nil, http.StatusNoContent)
			if left := featureServersKeySecrets(t, "", provider); len(left) != 0 {
				t.Errorf("%s: key Secret remains after removal", provider)
			}
		}
		unconfigured(t)
	})

	t.Run("an empty key and an unknown provider are refused", func(t *testing.T) {
		checkedWorkloadRequest(t, admin, http.MethodPut, secretPath("nexus"), map[string]any{"apiKey": ""}, http.StatusUnprocessableEntity)
		checkedWorkloadRequest(t, admin, http.MethodPut, secretPath("modrinth"), map[string]any{"apiKey": "x"}, http.StatusBadRequest)
		if len(featureServersKeySecrets(t, "", "nexus"))+len(featureServersKeySecrets(t, "", "modrinth")) != 0 {
			t.Error("a refused key was stored")
		}
	})
}

// The standalone panel has its own database and login limiter, so this spends
// none of the shared panel's logins.
func TestFeatureServers_StandaloneRegistryKeys(t *testing.T) {
	t.Parallel()
	p := &standalonePanel{t: t, password: recoveryRandom(t)}
	p.install(standaloneAllowedCIDR(t))
	p.bootstrapAdmin()
	admin := p.login()
	const path = "/admin/registries/nexus/secret"
	// If-None-Match asks to store only when no key exists yet, which shows
	// whether the panel holds one.
	create := func(t *testing.T, key string) int {
		t.Helper()
		body, err := json.Marshal(map[string]string{"apiKey": key})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, admin.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Gameplane-CSRF", admin.CSRF)
		req.Header.Set("If-None-Match", "*")
		resp, err := admin.HTTP.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	expect := func(t *testing.T, got, want int) {
		t.Helper()
		if got != want {
			t.Fatalf("status %d, want %d", got, want)
		}
	}

	t.Run("the standalone panel keeps registry keys in its database", func(t *testing.T) {
		expect(t, create(t, "e2e-not-a-real-key-1"), http.StatusOK)
		p.expect(admin, http.MethodPut, path, map[string]any{"apiKey": "e2e-not-a-real-key-2"}, http.StatusOK)
		if secrets := featureServersKeySecrets(t, standaloneNamespace, "nexus"); len(secrets) != 0 {
			t.Fatal("the standalone panel wrote a Kubernetes Secret")
		}
		p.restart()
		admin.Close()
		admin = p.login()
		expect(t, create(t, "e2e-not-a-real-key-3"), http.StatusPreconditionFailed)
		p.expect(admin, http.MethodDelete, path, nil, http.StatusNoContent)
		expect(t, create(t, "e2e-not-a-real-key-3"), http.StatusOK)
	})
}
