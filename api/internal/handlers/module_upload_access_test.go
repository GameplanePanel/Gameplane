package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestUploadBundleChecksNamedSourceAndSharedInstallations(t *testing.T) {
	restricted := newUploadSource("limited")
	restricted.Object["spec"].(map[string]any)["allow"] = []any{"building-*"}
	module := newModule("private-alias", map[string]any{"source": map[string]any{"name": "original"}, "name": "factorio"})
	k := fakeKubeClient(newUploadSource("original"), newUploadSource("other"), restricted, module)
	router := mountModulesRouter(t, k)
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
		ObjectMeta: metav1.ObjectMeta{Name: "module-upload-factorio", UID: "bundle-uid", ResourceVersion: "1", Labels: map[string]string{labelModuleUpload: "true", labelUploadModuleName: "factorio"}},
		Data:       map[string]string{"module.yaml": strings.ReplaceAll(uploadModuleYAML, "factorio", "other")},
	}
	if _, err := cms.Create(t.Context(), current, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	router := mountModulesRouter(t, k)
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

func uploadRecord(name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "gameplane-system", UID: types.UID(name + "-uid"), ResourceVersion: "1",
			Labels: map[string]string{labelModuleUpload: "true", labelUploadModuleName: "factorio"}},
		Data: map[string]string{"module.yaml": uploadModuleYAML},
	}
}

func TestUploadRequiresIdentifiedBundle(t *testing.T) {
	cm := uploadRecord("module-upload-factorio")
	if !uploadMatches(cm, "factorio") {
		t.Fatal("identified ConfigMap with a plain-text manifest was rejected")
	}
	for _, scenario := range []string{
		"empty", "missing UID", "missing version", "different module",
		"unmanaged", "missing package label", "different package label", "deleting",
	} {
		t.Run(scenario, func(t *testing.T) {
			cm := uploadRecord("module-upload-factorio")
			switch scenario {
			case "unmanaged":
				delete(cm.Labels, labelModuleUpload)
			case "missing package label":
				delete(cm.Labels, labelUploadModuleName)
			case "different package label":
				cm.Labels[labelUploadModuleName] = "other"
			case "deleting":
				now := metav1.Now()
				cm.DeletionTimestamp = &now
			case "empty":
				cm.Data = nil
			case "missing UID":
				cm.UID = ""
			case "missing version":
				cm.ResourceVersion = ""
			case "different module":
				cm.BinaryData = map[string][]byte{"module.yaml": []byte("name: other")}
			}
			if uploadMatches(cm, "factorio") {
				t.Fatal("unidentified ConfigMap accepted as the selected upload")
			}
		})
	}
}

func TestUploadRechecksAuthorityForEachMutation(t *testing.T) {
	for _, scenario := range []string{"revoke before update", "logout between deletes"} {
		t.Run(scenario, func(t *testing.T) {
			k := fakeKubeClient(newUploadSource("uploads"))
			api := kubefake.NewClientset(uploadRecord("module-upload-factorio"), uploadRecord("alternate"))
			k.Typed = api
			editor := moduleSourceEditor()
			editor.Perms[scope.DefaultCluster]["*"]["moduleSources:upload"] = struct{}{}
			rt, router := catalogSession(t, k, editor)
			method, path, trigger, wantDeletes := http.MethodPost, "/modules/sources/uploads/upload", "get", 0
			if scenario == "logout between deletes" {
				method, path, trigger, wantDeletes = http.MethodDelete, path+"/factorio", "delete", 1
			}
			observed := false
			api.PrependReactor(trigger, "configmaps", func(ktesting.Action) (bool, runtime.Object, error) {
				observed = true
				var err error
				if trigger == "get" {
					_, err = rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE permission='moduleSources:upload' AND role_name LIKE 'reader-%'")
				} else {
					err = auth.NewSessionStore(rt.Store).DeleteForUser(t.Context(), editor.ID)
				}
				if err != nil {
					t.Fatal(err)
				}
				return false, nil, nil
			})
			req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), editor), method, path, bytes.NewReader(bundleTarGz(t, validBundleFiles())))
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			deletes := 0
			for _, a := range api.Actions() {
				if a.Matches("update", "configmaps") {
					t.Fatal("upload overwritten after revocation")
				}
				if a.Matches("delete", "configmaps") {
					deletes++
				}
			}
			if !observed || rr.Code != http.StatusForbidden || deletes != wantDeletes {
				t.Fatalf("observed=%t deletes=%d status=%d %s", observed, deletes, rr.Code, rr.Body)
			}
		})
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
