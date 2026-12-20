package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func mountResourcesRouter(k *kube.Client) *chi.Mux {
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r := chi.NewRouter()
	MountResources(r, reg, nil)
	return r
}

func TestResources_NamespacedCRUD(t *testing.T) {
	k := fakeKubeClient(redactTemplate(), newServerObj("gameplane-games", "alpha"))
	r := adminWorkloadRoutes(t, k)

	t.Run("list namespaced", func(t *testing.T) {
		rr := do(t, r, "GET", "/servers/", nil)
		if rr.Code != 200 {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})

	t.Run("get one", func(t *testing.T) {
		rr := do(t, r, "GET", "/servers/alpha", nil)
		if rr.Code != 200 {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})

	t.Run("get missing → 404", func(t *testing.T) {
		rr := do(t, r, "GET", "/servers/ghost", nil)
		if rr.Code != 404 {
			t.Fatalf("got %d", rr.Code)
		}
	})

	t.Run("create", func(t *testing.T) {
		body := map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "GameServer",
			"metadata":   map[string]any{"name": "beta"},
			"spec":       map[string]any{"templateRef": map[string]any{"name": "minecraft"}},
		}
		rr := do(t, r, "POST", "/servers/", body)
		if rr.Code != http.StatusCreated {
			t.Fatalf("got %d %s, want 201", rr.Code, rr.Body)
		}
	})

	t.Run("delete", func(t *testing.T) {
		rr := do(t, r, "DELETE", "/servers/alpha", nil)
		if rr.Code != http.StatusNoContent {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})
}

func TestResources_DecodeBadJSON(t *testing.T) {
	k := fakeKubeClient()
	r := adminWorkloadRoutes(t, k)
	for _, body := range []string{"not json", "null", `[]`, `{}{}`, "{\"metadata\":{\"name\":\"\xff\"}}"} {
		rr := doRaw(t, r, "POST", "/servers/", body)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("malformed resource = %d %s, want 400", rr.Code, rr.Body)
		}
	}
	if len(k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions()) != 0 {
		t.Fatal("malformed resource reached Kubernetes")
	}
}

func TestResources_ClusterScoped(t *testing.T) {
	// gametemplates are cluster-scoped — no namespace in path.
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": "minecraft"},
		"spec":       map[string]any{"image": "x", "game": "minecraft", "version": "1"},
	}
	k := fakeKubeClient()
	r := mountResourcesRouter(k)
	rr := doWithUser(t, r, "POST", "/templates/", body, testAdminUser())
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s, want 201", rr.Code, rr.Body)
	}
	rr = do(t, r, "GET", "/templates/minecraft", nil)
	if rr.Code != 200 {
		t.Fatalf("get: %d %s", rr.Code, rr.Body)
	}
}

func TestTemplateAuthoringRequiresClusterAdminDuty(t *testing.T) {
	editor := testOperatorUser()
	editor.Perms["local"]["*"] = map[string]struct{}{"templates:write": {}, "templates:create": {}, "templates:edit": {}, "templates:read": {}}
	editor.Perms["other"] = map[string]map[string]struct{}{"*": {"templates:admin": {}}}
	live := templateObj("minecraft", nil)
	live.Object["spec"] = map[string]any{"image": "trusted", "displayName": "old"}
	r := mountResourcesRouter(fakeKubeClient(live))
	if rr := doWithUser(t, r, "POST", "/templates/", live.Object, editor); rr.Code != http.StatusForbidden {
		t.Fatalf("create without local authoring: %d %s", rr.Code, rr.Body)
	}
	for _, field := range []string{"image", "command", "args", "env", "versions", "agent", "modpack", "futureField", "omitted"} {
		desired := live.DeepCopy()
		spec := desired.Object["spec"].(map[string]any)
		if field == "omitted" {
			delete(spec, "image")
		} else {
			spec[field] = "changed"
		}
		if rr := doWithUser(t, r, "PUT", "/templates/minecraft", desired.Object, editor); rr.Code != http.StatusForbidden {
			t.Fatalf("edit %s without local authoring: %d %s", field, rr.Code, rr.Body)
		}
	}
	display := live.DeepCopy()
	display.Object["spec"].(map[string]any)["displayName"] = "new"
	if rr := doWithUser(t, r, "PUT", "/templates/minecraft", display.Object, editor); rr.Code != http.StatusOK {
		t.Fatalf("display edit: %d %s", rr.Code, rr.Body)
	}
	editor.Perms["local"]["*"]["templates:admin"] = struct{}{}
	display.Object["spec"].(map[string]any)["image"] = "new"
	if rr := doWithUser(t, r, "PUT", "/templates/minecraft", display.Object, editor); rr.Code != http.StatusOK {
		t.Fatalf("authorized image edit: %d %s", rr.Code, rr.Body)
	}
}

func TestResources_ManagedTemplateBlocked(t *testing.T) {
	tmpl := newServerObj("", "minecraft")
	// Re-shape into a GameTemplate-shaped object with the managed-by label.
	tmpl.Object["apiVersion"] = "gameplane.local/v1alpha1"
	tmpl.Object["kind"] = "GameTemplate"
	delete(tmpl.Object["metadata"].(map[string]any), "namespace")
	tmpl.SetLabels(map[string]string{
		"gameplane.local/managed-by":  "Module",
		"gameplane.local/module-name": "minecraft-vanilla",
	})

	k := fakeKubeClient(tmpl)
	r := mountResourcesRouter(k)

	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": "minecraft"},
		"spec":       map[string]any{"image": "x"},
	}

	rr := do(t, r, "PUT", "/templates/minecraft", body)
	if rr.Code != http.StatusConflict {
		t.Fatalf("put managed: got %d %s", rr.Code, rr.Body)
	}

	rr = do(t, r, "DELETE", "/templates/minecraft", nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("delete managed: got %d", rr.Code)
	}
}

func TestResourceDecoderRejectsAmbiguousCredentialInputs(t *testing.T) {
	for _, body := range []string{
		`{"spec":{"env":[],"env":[{"name":"CF_API_KEY","value":"secondary"}]}}`,
		`{"metadata":{"name":"first","n\u0061me":"second"}}`,
		`{"spec":{}}{"spec":{}}`,
		`null`,
	} {
		if _, err := decode(io.NopCloser(strings.NewReader(body))); err == nil {
			t.Fatalf("accepted ambiguous request %s", body)
		}
	}
	if _, err := decode(io.NopCloser(strings.NewReader(`{"spec":{"config":{"key":"one","KEY":"two"}}}`))); err != nil {
		t.Fatalf("conflated case-sensitive configuration keys: %v", err)
	}
}

func TestDecode_OversizeRejected(t *testing.T) {
	// A valid JSON prefix followed only by whitespace still counts in full.
	const payload = `{"apiVersion":"gameplane.local/v1alpha1","kind":"GameServer","metadata":{"name":"alpha"},"spec":{"templateRef":{"name":"minecraft"}}}`
	body := payload + strings.Repeat(" ", maxBodyBytes-len(payload))
	k := fakeKubeClient(redactTemplate())
	r := adminWorkloadRoutes(t, k)
	for _, oversized := range []string{body + " ", `{"spec":{"junk":"` + strings.Repeat("a", maxBodyBytes) + `"}}`} {
		if rr := doRaw(t, r, "POST", "/servers/", oversized); rr.Code != http.StatusBadRequest {
			t.Fatalf("oversize = %d, want 400", rr.Code)
		}
	}
	if len(k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions()) != 0 {
		t.Fatal("oversize body reached Kubernetes")
	}
	if rr := doRaw(t, r, "POST", "/servers/", body); rr.Code != http.StatusCreated {
		t.Fatalf("exactly at the limit = %d %s, want 201", rr.Code, rr.Body)
	}
}

// doRaw posts a literal string body, bypassing JSON-encoding so we can
// send malformed payloads to test the parser.
func doRaw(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}
