package handlers

import (
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestUploadBundleChecksNamedSourceAndSharedInstallations(t *testing.T) {
	restricted := newUploadSource("limited")
	restricted.Object["spec"].(map[string]any)["allow"] = []any{"building-*"}
	module := newModule("private-alias", map[string]any{"source": map[string]any{"name": "original"}, "name": "factorio"})
	k := fakeKubeClient(newUploadSource("original"), newUploadSource("other"), restricted, module)
	router := mountModulesRouter(k)
	bundle := bundleTarGz(t, validBundleFiles())
	if rr := doBytes(t, router, http.MethodPost, "/modules/sources/limited/upload", bundle); rr.Code != 403 {
		t.Fatalf("disallowed package upload: %d %s", rr.Code, rr.Body)
	}
	if rr := doBytes(t, router, http.MethodPost, "/modules/sources/other/upload", bundle); rr.Code != 201 {
		t.Fatalf("permitted upload: %d %s", rr.Code, rr.Body)
	}
	for _, tc := range []struct {
		target string
		status int
	}{
		{"limited/upload/factorio", 403},
		{"other/upload/factorio", 409},
		{"other/upload/factorio,other", 400},
	} {
		rr := doWithUser(t, router, http.MethodDelete, "/modules/sources/"+tc.target, nil, moduleSourceEditor())
		if rr.Code != tc.status || strings.Contains(rr.Body.String(), "private-alias") {
			t.Errorf("%s: %d %s", tc.target, rr.Code, rr.Body)
		}
	}
	if _, err := k.Typed.CoreV1().ConfigMaps("gameplane-system").Get(t.Context(), "module-upload-factorio", metav1.GetOptions{}); err != nil {
		t.Fatalf("active bundle removed: %v", err)
	}
}

func TestUploadBundleRefusesMismatchedConfigMap(t *testing.T) {
	k := fakeKubeClient(newUploadSource("uploads"))
	cms := k.Typed.CoreV1().ConfigMaps("gameplane-system")
	current := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "module-upload-factorio", Labels: map[string]string{labelModuleUpload: "true", labelUploadModuleName: "factorio"}},
		Data:       map[string]string{"module.yaml": strings.ReplaceAll(uploadModuleYAML, "factorio", "other")},
	}
	if _, err := cms.Create(t.Context(), current, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	router := mountModulesRouter(k)
	upload := "/modules/sources/uploads/upload"
	if rr := doBytes(t, router, http.MethodPost, upload, bundleZip(t, validBundleFiles())); rr.Code != 409 {
		t.Fatalf("replaced wrong package: %d %s", rr.Code, rr.Body)
	}
	if rr := do(t, router, http.MethodDelete, upload+"/factorio", nil); rr.Code != 409 {
		t.Fatalf("deleted wrong package: %d %s", rr.Code, rr.Body)
	}
	after, err := cms.Get(t.Context(), current.Name, metav1.GetOptions{})
	if err != nil || after.Data["module.yaml"] != current.Data["module.yaml"] {
		t.Fatalf("bundle changed %v %v", after, err)
	}
}

func TestModuleExtractionRejectsAmbiguousMembers(t *testing.T) {
	for _, name := range []string{"wrapper/../factorio/module.yaml", "factorio/./module.yaml", "factorio\\module.yaml"} {
		for _, build := range []func(*testing.T, map[string]string) []byte{bundleZip, bundleTarGz} {
			files := validBundleFiles()
			files[name] = uploadModuleYAML
			if _, err := extractUploadArchive(build(t, files)); err == nil {
				t.Errorf("ambiguous archive path %q accepted", name)
			}
		}
	}
}
