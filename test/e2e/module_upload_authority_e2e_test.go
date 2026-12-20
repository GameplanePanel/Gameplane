//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Reuse the existing multi-cluster logins. A role on the paired cluster
// cannot authorize publication on the home cluster, even in the same session.
func checkInstalledUpload(t *testing.T, admin, publisher *APIClient, userID, remote string) {
	t.Helper()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	pkg, install := "package-"+suffix, "installation-"+suffix
	source, alias := "source-"+suffix, "alias-"+suffix
	for _, name := range []string{source, alias} {
		checkedWorkloadRequest(t, admin, http.MethodPost, "/modules/sources",
			map[string]any{"name": name, "type": "upload", "allow": []string{pkg}}, http.StatusCreated)
		t.Cleanup(func() {
			_ = envInstance.Dyn.Resource(moduleSourceGVR).Delete(context.Background(), name, metav1.DeleteOptions{})
		})
	}
	grant := func(cluster, role string, keys ...string) {
		t.Helper()
		createE2EWorkloadRole(t, admin, role, cluster, "*", keys)
		assignE2EWorkloadRole(t, admin, userID, role, cluster, "*")
	}
	grant("local", "upload-"+suffix, "moduleSources:read", "moduleSources:upload")
	upload := func(name string, dry bool, bundle []byte, want int) {
		t.Helper()
		path := "/modules/sources/" + name + "/upload"
		if dry {
			path += "?dryRun=true"
		}
		status, body := postUploadBudgetBundle(t, publisher, path, bundle)
		if status != want || strings.Contains(body, install) {
			t.Fatalf("publication through %s returned %d, want %d: %s", path, status, want, body)
		}
	}
	cms := envInstance.K8s.CoreV1().ConfigMaps(credentialsNS)
	cmName := "module-upload-" + pkg
	upload(source, false, uploadBudgetBundle(t, pkg, nil), http.StatusCreated)
	t.Cleanup(func() { _ = cms.Delete(context.Background(), cmName, metav1.DeleteOptions{}) })
	base, err := cms.Get(t.Context(), cmName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	old := base.BinaryData["template.yaml"]
	changed := bytes.Replace(old, []byte("busybox:1.36"), []byte("busybox:1.37"), 1)
	if bytes.Equal(old, changed) {
		t.Fatal("missing initial container image")
	}
	replacement := uploadBudgetBundle(t, pkg, map[string][]byte{pkg + "/template.yaml": changed})
	upload(alias, true, replacement, http.StatusOK)
	checkedWorkloadRequest(t, admin, http.MethodPost, "/modules", map[string]string{
		"name": install, "source": source, "module": pkg, "version": "1.0.0",
	}, http.StatusCreated)
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(moduleGVR).Delete(context.Background(), install, metav1.DeleteOptions{})
	})

	original := waitUploadTemplate(t, install, "busybox:1.36")
	upgrade := []string{"modules:catalog:read", "modules:installed:read", "modules:upgrade"}
	grant(remote, "upgrade-remote-"+suffix, upgrade...)
	upload(source, true, replacement, http.StatusForbidden)
	upload(alias, false, replacement, http.StatusForbidden)
	current, err := cms.Get(t.Context(), cmName, metav1.GetOptions{})
	if err != nil || current.UID != base.UID || current.ResourceVersion != base.ResourceVersion || !bytes.Equal(current.BinaryData["template.yaml"], old) {
		t.Fatalf("denied upload changed the live package: %v", err)
	}

	grant("local", "upgrade-local-"+suffix, upgrade...)
	upload(alias, true, replacement, http.StatusOK)
	upload(alias, false, replacement, http.StatusCreated)
	applied := waitUploadTemplate(t, install, "busybox:1.37")
	if applied.GetUID() != original.GetUID() || applied.GetAnnotations()["gameplane.local/module-digest"] == original.GetAnnotations()["gameplane.local/module-digest"] {
		t.Fatal("the installed template did not roll forward under its own UID and a new digest")
	}
	revokeE2EWorkloadRole(t, admin, userID, "upgrade-local-"+suffix, "local", "*")
	upload(source, false, uploadBudgetBundle(t, pkg, nil), http.StatusForbidden)
	current, err = cms.Get(t.Context(), cmName, metav1.GetOptions{})
	if err != nil || !bytes.Equal(current.BinaryData["template.yaml"], changed) {
		t.Fatalf("revoked publisher changed installed bytes: %v", err)
	}
	revokeE2EWorkloadRole(t, admin, userID, "upgrade-remote-"+suffix, remote, "*")
	revokeE2EWorkloadRole(t, admin, userID, "upload-"+suffix, "local", "*")
}

func waitUploadTemplate(t *testing.T, name, image string) *unstructured.Unstructured {
	t.Helper()
	var template *unstructured.Unstructured
	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		obj, err := envInstance.Dyn.Resource(gameTemplateGVR).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		got, _, _ := unstructured.NestedString(obj.Object, "spec", "image")
		if got != image || obj.GetAnnotations()["gameplane.local/module-digest"] == "" {
			return false, fmt.Sprintf("template %s has image %q, waiting for %q and digest", name, got, image)
		}
		template = obj
		return true, ""
	})
	return template
}
