package handlers

import (
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func moduleSourceEditor() *auth.User {
	return &auth.User{ID: 49, Perms: map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {"*": {"moduleSources:read": {}, "moduleSources:create": {}, "moduleSources:edit": {}, "moduleSources:delete": {}, "moduleSources:removeUpload": {}}},
	}}
}

func moduleSourceSpec(backend, endpoint, secret string, insecure bool) map[string]any {
	spec := map[string]any{"url": endpoint}
	if insecure {
		spec["insecure"] = true
	}
	key := "secretRef"
	if backend == "oci" {
		key = "pullSecretRef"
		spec["modules"] = []any{map[string]any{"name": "games"}}
	}
	if secret != "" {
		spec[key] = map[string]any{"name": secret}
	}
	return map[string]any{"type": backend, backend: spec}
}

func TestModuleSourceTransportCredentialsRequirePrimaryAdmin(t *testing.T) {
	admin := auth.UserFromContext(settingsAdminContext(t.Context()))
	editor := moduleSourceEditor()
	for _, tc := range []struct{ backend, url, other string }{
		{"http", "https://packages.example/b", "https://other.example/b"},
		{"git", "https://git.example/games", "https://other.example/games"},
		{"oci", "registry.example:5000/games", "other.example/games"},
	} {
		t.Run(tc.backend, func(t *testing.T) {
			k := fakeKubeClient()
			router := rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: clusterTestRegistry(k)}, nil)(mountModulesRouter(k))
			const path = "/modules/sources"
			body := moduleSourceSpec(tc.backend, tc.url, "pull", false)
			body["name"] = "first"
			if rr := doWithUser(t, router, http.MethodPost, path, body, editor); rr.Code != 403 {
				t.Fatalf("delegate linked credential: %d %s", rr.Code, rr.Body)
			}
			if rr := doWithUser(t, router, http.MethodPost, path, body, admin); rr.Code != 201 {
				t.Fatalf("primary admin: %d %s", rr.Code, rr.Body)
			}
			for _, who := range []*auth.User{editor, admin} {
				response := doWithUser(t, router, http.MethodGet, path, nil, who)
				field := `"canLinkCredential":false`
				if who == admin {
					field = `"canLinkCredential":true`
				}
				if response.Code != 200 || !strings.Contains(response.Body.String(), field) || !strings.Contains(response.Body.String(), tc.url) {
					t.Fatalf("capability=%s: %d %s", field, response.Code, response.Body)
				}
				for _, desired := range []map[string]any{
					moduleSourceSpec(tc.backend, tc.other, "pull", false),
					moduleSourceSpec("http", "https://third.example", "pull", false),
				} {
					if rr := doWithUser(t, router, http.MethodPut, path+"/first", desired, who); rr.Code != 403 {
						t.Fatalf("reused credential across recipients: %d %s", rr.Code, rr.Body)
					}
				}
				if tc.backend != "git" {
					if rr := doWithUser(t, router, http.MethodPut, path+"/first", moduleSourceSpec(tc.backend, tc.url, "pull", true), who); rr.Code != 403 {
						t.Fatalf("weaker transport: %d %s", rr.Code, rr.Body)
					}
				}
			}
			alias := moduleSourceSpec(tc.backend, tc.other, "pull", false)
			alias["name"] = "alias"
			if rr := doWithUser(t, router, http.MethodPost, path, alias, admin); rr.Code != 403 {
				t.Fatalf("shared across recipients: %d %s", rr.Code, rr.Body)
			}
			body["refreshInterval"] = "3h"
			if rr := doWithUser(t, router, http.MethodPut, path+"/first", body, editor); rr.Code != 200 {
				t.Fatalf("unchanged link: %d %s", rr.Code, rr.Body)
			}
			replacement := moduleSourceSpec(tc.backend, tc.other, "distinct", false)
			if rr := doWithUser(t, router, http.MethodPut, path+"/first", replacement, editor); rr.Code != 403 {
				t.Fatalf("delegate replaced credential: %d %s", rr.Code, rr.Body)
			}
			if rr := doWithUser(t, router, http.MethodPut, path+"/first", replacement, admin); rr.Code != 200 {
				t.Fatalf("admin replacement: %d %s", rr.Code, rr.Body)
			}
			if rr := doWithUser(t, router, http.MethodPut, path+"/first", moduleSourceSpec(tc.backend, tc.url, "", false), editor); rr.Code != 200 {
				t.Fatalf("detaching credential: %d %s", rr.Code, rr.Body)
			}
			if rr := doWithUser(t, router, http.MethodPut, path+"/first", body, editor); rr.Code != 403 {
				t.Fatalf("relinked detached credential: %d %s", rr.Code, rr.Body)
			}
		})
	}
}

func TestModuleSourceEditPreservesOnlyMatchingPrivateURL(t *testing.T) {
	const endpoint = "https://redacted:private-password@packages.example/game?private-token=1#private-fragment"
	const visible = "https://packages.example/game"
	src := newSource("game", []any{map[string]any{"name": "sample", "reference": endpoint + "/dir"}})
	src.Object["spec"] = moduleSourceSpec("http", endpoint, "web-token", false)
	src.SetAnnotations(map[string]string{"last-applied": endpoint})
	src.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{
		"type": "Synced", "status": "False", "reason": "IndexFailed", "message": endpoint, "extra": endpoint,
	}}
	k := fakeKubeClient(src)
	router := mountModulesRouter(k)
	editor := moduleSourceEditor()
	rr := doWithUser(t, router, http.MethodGet, "/modules/sources", nil, editor)
	if rr.Code != 200 || strings.Contains(rr.Body.String(), "private-") || !strings.Contains(rr.Body.String(), visible) || !strings.Contains(rr.Body.String(), `"urlRedacted":true`) || !strings.Contains(rr.Body.String(), "IndexFailed") {
		t.Fatalf("projected sources: %d %s", rr.Code, rr.Body)
	}
	const path = "/modules/sources/game"
	spec := moduleSourceSpec("http", visible, "web-token", false)
	spec["allow"] = []any{"sample"}
	if rr := doWithUser(t, router, http.MethodPut, path, spec, editor); rr.Code != 200 || strings.Contains(rr.Body.String(), "private-") {
		t.Fatalf("round trip: %d %s", rr.Code, rr.Body)
	}
	stored, err := k.Dynamic.Resource(kube.GVRModuleSource).Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil || strAt(stored, "spec", "http", "url") != endpoint {
		t.Fatalf("URL lost during unrelated edit: %v %v", stored, err)
	}
	for _, spec := range []map[string]any{
		moduleSourceSpec("http", visible, "", true),
		moduleSourceSpec("http", visible+"?new-token=x", "", false),
	} {
		if rr := doWithUser(t, router, http.MethodPut, path, spec, editor); rr.Code != 403 {
			t.Fatalf("unapproved hidden data: %d %s", rr.Code, rr.Body)
		}
	}
	changed := "https://new.example/game"
	if rr := doWithUser(t, router, http.MethodPut, path, moduleSourceSpec("http", changed, "", false), editor); rr.Code != 200 {
		t.Fatalf("detachment: %d %s", rr.Code, rr.Body)
	}
	stored, err = k.Dynamic.Resource(kube.GVRModuleSource).Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil || strAt(stored, "spec", "http", "url") != changed || strAt(stored, "spec", "http", "secretRef", "name") != "" {
		t.Fatalf("hidden credential transferred: %v %v", stored, err)
	}
}

func TestModuleSourceRejectsAmbiguousCredentialsAndOCITraversal(t *testing.T) {
	router := mountModulesRouter(fakeKubeClient())
	for _, raw := range []string{
		`{"name":"sample","type":"git","git":{"url":"https://a.example","URL":"https://b.example"}}`,
		`{"name":"sample","type":"upload"}{}`,
	} {
		if rr := doBytes(t, router, http.MethodPost, "/modules/sources", []byte(raw)); rr.Code != 400 {
			t.Fatalf("ambiguous payload: %d %s", rr.Code, rr.Body)
		}
	}
	for _, endpoint := range []string{"ssh://git@git.example/sources", "git@git.example:org/sources"} {
		loc := moduleURL("git", endpoint)
		if loc.public != endpoint || loc.private() {
			t.Errorf("standard SSH identity hidden: %#v", loc)
		}
	}
	body := ociBody("upstream")
	spec := body["oci"].(map[string]any)
	spec["modules"] = []any{map[string]any{"name": "../../other.example/bundle"}}
	if rr := doWithUser(t, router, http.MethodPost, "/modules/sources", body, moduleSourceEditor()); rr.Code != 400 {
		t.Fatalf("escaped registry: %d %s", rr.Code, rr.Body)
	}
	src := newSource("invalid", nil)
	for _, raw := range []string{"https:private-user:private-password@host", "https://secret@host%zz", "private-user:private-password@host/dir"} {
		src.Object["spec"] = moduleSourceSpec("http", raw, "", false)
		if s, _, _ := unstructured.NestedString(publicModuleSource(src).Object, "spec", "http", "url"); strings.Contains(s, "private-") || strings.Contains(s, "secret") {
			t.Errorf("malformed URL exposed: %q", s)
		}
	}
}
