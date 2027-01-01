//go:build e2e

package e2e

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// featureContentBundle returns the files of a minimal module at version 0.1.0.
func featureContentBundle(name string) map[string][]byte {
	return map[string][]byte{
		"module.yaml": []byte("apiVersion: gameplane.local/module/v1\nname: " + name +
			"\ndisplayName: " + name + "\nversion: 0.1.0\ngame: " + name + "\nsummary: e2e module\n"),
		"template.yaml": []byte("apiVersion: gameplane.local/v1alpha1\nkind: GameTemplate\nmetadata:\n  name: " + name +
			"\nspec:\n  displayName: " + name + "\n  game: " + name + "\n  version: \"0.1.0\"\n  image: busybox:1.36\n" +
			"  command: [\"sh\", \"-c\", \"sleep 100000\"]\n" +
			"  ports:\n    - { name: noop, containerPort: 12345, advertise: true, protocol: TCP }\n"),
		"README.md": []byte("# " + name + "\n"),
	}
}

// featureContentIndexed waits until a ModuleSource lists module and returns
// its catalog entry.
func featureContentIndexed(t *testing.T, source, module string) map[string]any {
	t.Helper()
	var entry map[string]any
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		got, err := envInstance.Dyn.Resource(moduleSourceGVR).Get(t.Context(), source, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		modules, _, _ := unstructured.NestedSlice(got.Object, "status", "modules")
		for _, raw := range modules {
			if m, ok := raw.(map[string]any); ok && m["name"] == module {
				entry = m
				return true, ""
			}
		}
		synced := findCondition(got.Object, "Synced")
		return false, source + " does not list " + module + ": " + asString(synced["message"])
	})
	return entry
}

// featureContentInstall installs module from source and checks the
// GameTemplate it produces.
func featureContentInstall(t *testing.T, cr, source, module, image string) *unstructured.Unstructured {
	t.Helper()
	modules := envInstance.Dyn.Resource(moduleGVR)
	featureContentCreate(t, modules, featureContentObject("Module", "", cr, map[string]any{
		"source": map[string]any{"name": source},
		"name":   module,
	}))
	mod := featureContentWaitStatus(t, modules, cr, "phase", "Ready", 3*time.Minute)
	tmpl, err := envInstance.Dyn.Resource(gameTemplateGVR).Get(t.Context(), cr, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get GameTemplate %s: %v", cr, err)
	}
	if got, _, _ := unstructured.NestedString(tmpl.Object, "spec", "image"); image != "" && got != image {
		t.Errorf("GameTemplate %s image=%q want %q", cr, got, image)
	}
	return mod
}

// featureContentSource creates a ModuleSource and removes it at the end.
func featureContentSource(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	spec["refreshInterval"] = "10m"
	featureContentCreate(t, envInstance.Dyn.Resource(moduleSourceGVR), featureContentObject("ModuleSource", "", name, spec))
}

func featureContentArchives(t *testing.T) (targz, zipped []byte) {
	t.Helper()
	var tgz, z bytes.Buffer
	gz := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(gz)
	for name, data := range featureContentBundle("e2e-content-targz") {
		hdr := &tar.Header{Name: "e2e-content-targz/" + name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(&z)
	for name, data := range featureContentBundle("e2e-content-zip") {
		w, err := zw.Create("e2e-content-zip/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return tgz.Bytes(), z.Bytes()
}

func TestFeatureContent_HTTPArchiveSource(t *testing.T) {
	t.Parallel()
	targz, zipped := featureContentArchives(t)
	featureContentConfigMap(t, "e2e-content-http-files", map[string][]byte{"modules.tar.gz": targz, "modules.zip": zipped})
	featureContentApply(t, "http.yaml")
	featureContentDeploymentReady(t, "e2e-content-http")

	for _, tc := range []struct{ name, file, module string }{
		{"tar.gz", "modules.tar.gz", "e2e-content-targz"},
		{"zip", "modules.zip", "e2e-content-zip"},
	} {
		t.Run(tc.name+" archive is indexed and installed", func(t *testing.T) {
			source := tc.module + "-source"
			featureContentSource(t, source, map[string]any{
				"type": "http",
				"http": map[string]any{
					"url":      "http://e2e-content-http.gameplane-system.svc:8000/" + tc.file,
					"insecure": true,
				},
			})
			featureContentIndexed(t, source, tc.module)
			featureContentInstall(t, tc.module, source, tc.module, "busybox:1.36")
		})
	}
}

func TestFeatureContent_GitSource(t *testing.T) {
	t.Parallel()
	const (
		host   = "e2e-content-git.gameplane-system.svc"
		url    = "ssh://git@" + host + "/home/git/repo.git"
		module = "e2e-content-git"
	)
	key, knownHosts := featureContentSSHServer(t, "e2e-content-git-keys", host)
	featureContentConfigMap(t, "e2e-content-git-bundle", featureContentBundle(module))
	featureContentApply(t, "git.yaml")
	featureContentDeploymentReady(t, module)
	featureContentSecret(t, "gameplane-system", &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "e2e-content-git-creds",
			Annotations: map[string]string{"gameplane.local/git-source-url": url},
		},
		Data: map[string][]byte{"ssh-privatekey": key, "known_hosts": knownHosts},
	})

	t.Run("a module is indexed from the pinned ref", func(t *testing.T) {
		const source = "e2e-content-git-source"
		featureContentSource(t, source, map[string]any{
			"type": "git",
			"git": map[string]any{
				"url": url, "ref": "v1",
				"secretRef": map[string]any{"name": "e2e-content-git-creds"},
			},
		})
		entry := featureContentIndexed(t, source, module)
		// master holds 0.2.0, the tag v1 holds 0.1.0.
		if entry["latestVersion"] != "0.1.0" {
			t.Errorf("latestVersion=%v want 0.1.0 from tag v1", entry["latestVersion"])
		}
		if digest := asString(entry["digest"]); !strings.HasPrefix(digest, "git:") {
			t.Errorf("digest=%q want git:<commit>", digest)
		}
		featureContentInstall(t, module, source, module, "busybox:1.36")
	})
}

func TestFeatureContent_UnreachableSourceModule(t *testing.T) {
	t.Parallel()
	const name = "e2e-content-unreachable"
	featureContentSource(t, name, map[string]any{
		"type": "oci",
		"oci": map[string]any{
			"url":      "gameplane-nonexistent-registry.invalid:5000",
			"insecure": true,
			"modules":  []any{map[string]any{"name": "ghost-game"}},
		},
	})
	modules := envInstance.Dyn.Resource(moduleGVR)
	featureContentCreate(t, modules, featureContentObject("Module", "", name, map[string]any{
		"source": map[string]any{"name": name},
		"name":   "ghost-game",
	}))

	t.Run("the source and its Module report the failure", func(t *testing.T) {
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			src, err := envInstance.Dyn.Resource(moduleSourceGVR).Get(t.Context(), name, metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			synced := findCondition(src.Object, "Synced")
			return synced["status"] == "False" && synced["reason"] == "IndexFailed",
				"source Synced=" + asString(synced["status"]) + " reason=" + asString(synced["reason"])
		})
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			mod, err := modules.Get(t.Context(), name, metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			lastError, _, _ := unstructured.NestedString(mod.Object, "status", "lastError")
			ready := findCondition(mod.Object, "Ready")
			return lastError != "" && ready["status"] == "False", "Module Ready=" + asString(ready["status"]) + " lastError=" + lastError
		})
		_, err := envInstance.Dyn.Resource(gameTemplateGVR).Get(t.Context(), name, metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			t.Fatalf("GameTemplate for an unreachable module: err=%v, want NotFound", err)
		}
		phase, err := modules.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got, _, _ := unstructured.NestedString(phase.Object, "status", "phase")
		if !slices.Contains([]string{"Pending", "Failed"}, got) {
			t.Errorf("Module phase=%q, want Pending or Failed", got)
		}
	})
}

// TestFeatureContent_TemplateInUse deletes a template that a server uses, both
// directly and through the API, then again once the server is gone.
func TestFeatureContent_TemplateInUse(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	name, gs := fmt.Sprintf("e2e-content-used-%d", suffix), fmt.Sprintf("e2e-content-used-gs-%d", suffix%1_000_000)
	templates := envInstance.Dyn.Resource(gameTemplateGVR)
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	featureContentCreate(t, templates, newBusyboxTemplate(name).Object)
	featureContentCreate(t, servers, featureContentObject("GameServer", ns, gs, map[string]any{
		"templateRef": map[string]any{"name": name},
	}))
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		tmpl, err := templates.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		used, _, _ := unstructured.NestedInt64(tmpl.Object, "status", "inUseCount")
		return used == 1, fmt.Sprintf("inUseCount=%d", used)
	})

	const why = "is still used by 1 game server(s)"
	if err := templates.Delete(t.Context(), name, metav1.DeleteOptions{}); !templateInUse(err) || !strings.Contains(err.Error(), why) {
		t.Fatalf("delete a template in use: %v, want a refusal", err)
	}
	resp, body, err := featureAdmin(t).Delete("/templates/" + name)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), why) {
		t.Fatalf("DELETE /templates/%s: status=%d body=%s, want 422 with the reason", name, resp.StatusCode, body)
	}
	if tmpl, err := templates.Get(t.Context(), name, metav1.GetOptions{}); err != nil || tmpl.GetDeletionTimestamp() != nil {
		t.Fatalf("the refused template is going away: %v", err)
	}

	featureContentDelete(t, servers, gs)
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		err := templates.Delete(t.Context(), name, metav1.DeleteOptions{})
		return err == nil, fmt.Sprintf("delete the unused template: %v", err)
	})
}
