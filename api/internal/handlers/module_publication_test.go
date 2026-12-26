package handlers

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func bundlePublisher(extra ...string) *auth.User {
	keys := map[string]struct{}{"moduleSources:read": {}, "moduleSources:upload": {}}
	for _, key := range extra {
		keys[key] = struct{}{}
	}
	return &auth.User{ID: 49, Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": keys}}}
}

func publishAs(t *testing.T, router http.Handler, actor *auth.User, path string, raw []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), actor), http.MethodPost, path, bytes.NewReader(raw))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	return rr
}

func assertNoBundleWrites(t *testing.T, k *kube.Client) {
	t.Helper()
	for _, a := range k.Typed.(*kubefake.Clientset).Actions() {
		if a.GetResource().Resource == "configmaps" && a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Fatalf("denied publication reached ConfigMap %s", a.GetVerb())
		}
	}
}

func TestInstalledBundleRequiresUpgrade(t *testing.T) {
	const path = "/modules/sources/uploads/upload"
	files := validBundleFiles()
	files["factorio/template.yaml"] = strings.ReplaceAll(uploadTemplateYAML, ":stable", ":replacement")
	bundle := bundleZip(t, files)
	for _, tc := range []struct {
		name, source string
		keys         []string
		allowed      bool
	}{
		{"direct", "uploads", nil, false},
		{"alias", "alias", nil, false},
		{"installer", "alias", []string{"modules:catalog:read", "modules:installed:read", "modules:install"}, false},
		{"missing catalog", "uploads", []string{"modules:upgrade", "modules:installed:read"}, false},
		{"missing installations", "uploads", []string{"modules:upgrade", "modules:catalog:read"}, false},
		{"upgrade", "alias", []string{"modules:catalog:read", "modules:installed:read", "modules:upgrade"}, true},
		{"historical manager", "alias", []string{"modules:read", "modules:manage"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := newModule("private-install", map[string]any{
				"source": map[string]any{"name": tc.source}, "name": "factorio", "version": "2.0.0",
			})
			k := fakeKubeClient(newUploadSource("uploads"), newUploadSource("alias"), mod)
			old := uploadRecord("module-upload-factorio")
			old.Data["template.yaml"] = uploadTemplateYAML
			k.Typed = kubefake.NewClientset(old)
			router := mountModulesRouter(t, k)
			actor := bundlePublisher(tc.keys...)
			for _, step := range []struct {
				suffix string
				want   int
			}{{"?dryRun=true", 200}, {"", 201}} {
				rr := publishAs(t, router, actor, path+step.suffix, bundle)
				want := step.want
				if !tc.allowed {
					want = http.StatusForbidden
				}
				if rr.Code != want || strings.Contains(rr.Body.String(), mod.GetName()) {
					t.Fatalf("%s: status %d, want %d: %s", step.suffix, rr.Code, want, rr.Body)
				}
				got, err := k.Typed.CoreV1().ConfigMaps("gameplane-system").Get(t.Context(), old.Name, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				if want != http.StatusCreated {
					assertNoBundleWrites(t, k)
					if got.Data["template.yaml"] != uploadTemplateYAML || len(got.BinaryData) != 0 {
						t.Fatal("refused write or preview changed installed bytes")
					}
				} else if string(got.BinaryData["template.yaml"]) != files["factorio/template.yaml"] || len(got.Data) != 0 {
					t.Fatal("permitted same-version change did not replace the intended content")
				}
			}
		})
	}
}

func TestUploadRechecksInstallationAfterPreview(t *testing.T) {
	const path = "/modules/sources/staging/upload"
	git := newSource("remote", nil)
	git.Object["spec"] = moduleSourceSpec("git", "https://example.org/module.git", "", false)
	k := fakeKubeClient(newUploadSource("staging"), newUploadSource("live"), git,
		newModule("factorio", map[string]any{"name": "other", "source": map[string]any{"name": "staging"}}),
		newModule("non-upload", map[string]any{"name": "factorio", "source": map[string]any{"name": "remote"}}))
	router := mountModulesRouter(t, k)
	actor := bundlePublisher()
	bundle := bundleTarGz(t, validBundleFiles())
	if rr := publishAs(t, router, actor, path+"?dryRun=true", bundle); rr.Code != 200 {
		t.Fatalf("unrelated installed package blocked preview: %d %s", rr.Code, rr.Body)
	}
	// No canonical ConfigMap exists yet. The new Module might be pending
	// or consuming a manually uploaded ConfigMap under another name.
	mod := newModule("new-installation", map[string]any{"name": "factorio", "source": map[string]any{"name": "live"}})
	mods := k.Dynamic.Resource(kube.GVRModule)
	if _, err := mods.Create(t.Context(), mod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if rr := publishAs(t, router, actor, path, bundle); rr.Code != 403 {
		t.Fatalf("stale preview authorized a new installation: %d %s", rr.Code, rr.Body)
	}
	assertNoBundleWrites(t, k)
	if err := mods.Delete(t.Context(), mod.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if rr := publishAs(t, router, actor, path, bundle); rr.Code != 201 {
			t.Fatalf("uninstalled package create or update: %d %s", rr.Code, rr.Body)
		}
	}
}

func TestUploadLookupFailsClosed(t *testing.T) {
	for _, resource := range []string{"modules", "modulesources"} {
		t.Run(resource, func(t *testing.T) {
			k := fakeKubeClient(newUploadSource("uploads"))
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", resource, func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("catalog unavailable")
			})
			rr := publishAs(t, mountModulesRouter(t, k), bundlePublisher(), "/modules/sources/uploads/upload", bundleZip(t, validBundleFiles()))
			if rr.Code < 500 {
				t.Fatalf("could not verify source consumers: %d %s", rr.Code, rr.Body)
			}
			assertNoBundleWrites(t, k)
		})
	}
}

func TestUploadRechecksUpgradeAtWrite(t *testing.T) {
	k := fakeKubeClient(newUploadSource("uploads"), newModule("active", map[string]any{
		"name": "factorio", "source": map[string]any{"name": "uploads"},
	}))
	actor := bundlePublisher("modules:catalog:read", "modules:installed:read", "modules:upgrade")
	rt, router := catalogSession(t, k, actor)
	var changed int64
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "modules", func(ktesting.Action) (bool, runtime.Object, error) {
		result, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE permission='modules:upgrade' AND role_name LIKE 'reader-%'")
		if err != nil {
			t.Fatal(err)
		}
		changed, err = result.RowsAffected()
		if err != nil {
			t.Fatal(err)
		}
		return false, nil, nil
	})
	rr := publishAs(t, router, actor, "/modules/sources/uploads/upload", bundleTarGz(t, validBundleFiles()))
	if changed != 1 || rr.Code != 403 {
		t.Fatalf("revoked %d grants, status %d: %s", changed, rr.Code, rr.Body)
	}
	assertNoBundleWrites(t, k)
}

func checkBuilderUploadAuthority(t *testing.T, req BuilderExportRequest) {
	t.Helper()
	mod := newModule("live-template", map[string]any{"name": req.Name, "source": map[string]any{"name": "other"}})
	k := fakeKubeClient(newUploadSource(req.TargetSource), newUploadSource("other"), mod)
	router := mountModulesRouter(t, k)
	actor := bundlePublisher("modules:author", "modules:catalog:read", "modules:installed:read")
	const path = "/modules/builder/export"
	offline := req
	offline.TargetSource = ""
	if rr := doWithUser(t, router, http.MethodPost, path, offline, actor); rr.Code != 200 || !strings.Contains(rr.Header().Get("Content-Disposition"), ".tar.gz") {
		t.Fatalf("offline export refused: %d", rr.Code)
	}
	if rr := doWithUser(t, router, http.MethodPost, path, req, actor); rr.Code != 403 || strings.Contains(rr.Body.String(), mod.GetName()) {
		t.Fatalf("builder published over an installation without upgrade: %d %s", rr.Code, rr.Body)
	}
	assertNoBundleWrites(t, k)
	actor.Perms[scope.DefaultCluster]["*"]["modules:upgrade"] = struct{}{}
	if rr := doWithUser(t, router, http.MethodPost, path, req, actor); rr.Code != 201 {
		t.Fatalf("authorized builder publication: %d %s", rr.Code, rr.Body)
	}
	got, err := k.Typed.CoreV1().ConfigMaps("gameplane-system").Get(t.Context(), "module-upload-"+req.Name, metav1.GetOptions{})
	if err != nil || string(got.BinaryData["template.yaml"]) != req.TemplateYaml {
		t.Fatalf("reviewed template was not published: %v", err)
	}
}
