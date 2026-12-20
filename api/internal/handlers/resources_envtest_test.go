//go:build envtest

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// TestResources_GameServerCRUDRoundTrip — POST a GameServer at /servers,
// confirm GET returns it, PUT mutates it, DELETE removes it. Verifies
// the dynamic client path end-to-end against a real apiserver with
// the Gameplane CRDs installed.
func TestResources_GameServerCRUDRoundTrip(t *testing.T) {
	request := gameServerEnv(t, secAuditSetup(t, kubeC))
	name := uniqueResourceName("smp")

	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
		},
	}

	// CREATE.
	resp := request(http.MethodPost, "/servers", body)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /servers status = %d, want 201; body=%s", resp.StatusCode, raw)
	}

	// GET.
	resp = request(http.MethodGet, "/servers/"+name, nil)
	raw := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /servers/%s status = %d", name, resp.StatusCode)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got["spec"].(map[string]any)["templateRef"].(map[string]any)["name"] != "minecraft" {
		t.Fatalf("GET round-trip lost templateRef: %#v", got["spec"])
	}

	// PUT (update). templateRef is immutable (F-047), so exercise the
	// generic update path via a mutable field instead: flip suspended and
	// confirm the on-cluster object reflects it. Changing templateRef via
	// PUT is covered separately by TestResources_GameServerUpdate_TemplateRefImmutable.
	got["spec"].(map[string]any)["suspend"] = true
	resp = request(http.MethodPut, "/servers/"+name, got)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /servers/%s status = %d; body=%s", name, resp.StatusCode, raw)
	}

	gs := getDynamic(t, gvrServers(), scope.DefaultNamespace, name)
	suspend, _, _ := unstructured.NestedBool(gs.Object, "spec", "suspend")
	if !suspend {
		t.Errorf("spec.suspend on cluster = %v, want true", suspend)
	}

	// DELETE.
	resp = request(http.MethodDelete, "/servers/"+name, nil)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /servers/%s status = %d; body=%s", name, resp.StatusCode, raw)
	}

	if _, err := kubeC.Dynamic.Resource(gvrServers()).
		Namespace(scope.DefaultNamespace).
		Get(context.Background(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("expected NotFound after DELETE, got err=%v", err)
	}
}

func TestScheduleDeletePreconditions(t *testing.T) {
	r, admin, _, _ := workloadEnvRoutes(t, secAuditSetup(t, kubeC))
	server := uniqueResourceName("scheduled-server")
	createServerForLifecycleTest(t, server)
	name := uniqueResourceName("scheduled")
	path := "/schedules/" + name
	schedule := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "BackupSchedule",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"serverRef": map[string]any{"name": server},
			"schedule":  "0 3 * * *",
			"strategy":  "volume-snapshot",
		},
	}
	create := func() unstructured.Unstructured {
		t.Helper()
		resp := doWithUser(t, r, http.MethodPost, "/schedules", schedule, admin).Result()
		raw := readBody(t, resp)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create schedule: %d %s", resp.StatusCode, raw)
		}
		var obj unstructured.Unstructured
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			t.Fatal(err)
		}
		return obj
	}
	remove := func(query string, want int) {
		t.Helper()
		resp := doWithUser(t, r, http.MethodDelete, path+query, nil, admin).Result()
		if body := readBody(t, resp); resp.StatusCode != want {
			t.Fatalf("DELETE %s%s = %d, want %d: %s", path, query, resp.StatusCode, want, body)
		}
	}
	conditions := func(uid, version string) string {
		return "?" + url.Values{"expectedUID": {uid}, "expectedResourceVersion": {version}}.Encode()
	}
	first := create()
	t.Cleanup(func() {
		if err := kubeC.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("clean up schedule %s: %v", name, err)
		}
	})
	uid, version := string(first.GetUID()), first.GetResourceVersion()
	if err := unstructured.SetNestedField(first.Object, "0 4 * * *", "spec", "schedule"); err != nil {
		t.Fatal(err)
	}
	resp := doWithUser(t, r, http.MethodPut, path, first.Object, admin).Result()
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("update schedule: %d %s", resp.StatusCode, body)
	}
	remove(conditions(uid, version), http.StatusConflict)
	remove("", http.StatusNoContent)

	replacement := create()
	current := replacement.GetResourceVersion()
	remove(conditions(uid, current), http.StatusConflict)
	remove("?expectedUID="+uid, http.StatusBadRequest)
	remove(conditions("", current), http.StatusBadRequest)
	remove(conditions(string(replacement.GetUID()), current), http.StatusNoContent)
}

// Both REST write endpoints must return the CRD's field-specific error.
func TestResources_ProbeHosts(t *testing.T) {
	serverRoutes, admin, _, _ := workloadEnvRoutes(t, secAuditSetup(t, kubeC))
	for _, tc := range []struct {
		kind, path string
		spec       map[string]any
	}{
		{"GameTemplate", "/templates", map[string]any{"displayName": "Probe", "game": "test", "version": "1", "image": "busybox"}},
		{"GameServer", "/servers", map[string]any{"templateRef": map[string]any{"name": "minecraft"}}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			name := uniqueResourceName("probe")
			httpGet := map[string]any{"port": "health", "host": "169.254.169.254"}
			tc.spec["probes"] = map[string]any{"readiness": map[string]any{"httpGet": httpGet}}
			obj := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": tc.kind,
				"metadata": map[string]any{"name": name}, "spec": tc.spec}
			write := func(method, path string, payload map[string]any) *http.Response {
				t.Helper()
				if tc.kind == "GameTemplate" {
					// Pass template authoring authorization to exercise CRD validation.
					return doWithUser(t, mountedR, method, path, payload, testAdminUser()).Result()
				}
				return doWithUser(t, serverRoutes, method, path, payload, admin).Result()
			}
			assertInvalid := func(method, path string, payload map[string]any, field string) {
				t.Helper()
				resp := write(method, path, payload)
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != http.StatusUnprocessableEntity || !bytes.Contains(body, []byte("spec.probes."+field)) {
					t.Fatalf("expected 422 identifying %s, got %d: %s (%v)", field, resp.StatusCode, body, err)
				}
			}
			assertInvalid(http.MethodPost, tc.path, obj, "readiness.httpGet.host")
			httpGet["host"] = ""
			resp := write(http.MethodPost, tc.path, obj)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("creating pod-local probe: %d: %s", resp.StatusCode, readBody(t, resp))
			}
			defer resp.Body.Close()
			var created unstructured.Unstructured
			if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
				t.Fatal(err)
			}
			path := tc.path + "/" + name
			defer func() {
				cleanup := write(http.MethodDelete, path, nil)
				if raw := readBody(t, cleanup); cleanup.StatusCode != http.StatusNoContent {
					t.Errorf("delete probe fixture %s: %d %s", path, cleanup.StatusCode, raw)
				}
			}()
			probe := map[string]any{"tcpSocket": map[string]any{"port": "health", "host": "localhost"}}
			if err := unstructured.SetNestedMap(created.Object, probe, "spec", "probes", "startup"); err != nil {
				t.Fatal(err)
			}
			assertInvalid(http.MethodPut, path, created.Object, "startup.tcpSocket.host")
		})
	}
}

// TestResources_GameServerUpdate_TemplateRefImmutable — PUT /servers/{name}
// with a changed spec.templateRef.name is rejected by the handler itself
// (409, before the request ever reaches the apiserver's CEL rule) with a
// clear message, and the on-cluster object is left untouched (F-047).
func TestResources_GameServerUpdate_TemplateRefImmutable(t *testing.T) {
	request := gameServerEnv(t, secAuditSetup(t, kubeC))
	name := uniqueResourceName("smp")

	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
		},
	}
	resp := request(http.MethodPost, "/servers", body)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /servers status = %d, want 201; body=%s", resp.StatusCode, raw)
	}
	t.Cleanup(func() {
		_ = kubeC.Dynamic.Resource(gvrServers()).
			Namespace(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	stored := getDynamic(t, gvrServers(), scope.DefaultNamespace, name)
	body["metadata"].(map[string]any)["resourceVersion"] = stored.GetResourceVersion()
	body["spec"].(map[string]any)["templateRef"] = map[string]any{"name": "valheim"}
	resp = request(http.MethodPut, "/servers/"+name, body)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusConflict {
		t.Fatalf("PUT /servers/%s (templateRef change) status = %d, want 409; body=%s",
			name, resp.StatusCode, raw)
	}

	gs := getDynamic(t, gvrServers(), scope.DefaultNamespace, name)
	gotTmpl, _, _ := unstructured.NestedString(gs.Object, "spec", "templateRef", "name")
	if gotTmpl != "minecraft" {
		t.Errorf("templateRef.name on cluster = %q, want unchanged \"minecraft\"", gotTmpl)
	}
}

// TestResources_TemplateIsClusterScoped — POST /templates without a
// namespace query, GET back. Templates are cluster-scoped; the handler
// must NOT route them through resolveNS.
func TestResources_TemplateIsClusterScoped(t *testing.T) {
	name := uniqueResourceName("tmpl")
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"displayName": "Test " + name,
			"game":        "test",
			"version":     "1",
			"image":       "ghcr.io/test/x:1",
		},
	}
	t.Cleanup(func() {
		_ = kubeC.Dynamic.Resource(gvrTemplates()).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	resp := doWithUser(t, mountedR, http.MethodPost, "/templates", body, testAdminUser()).Result()
	if raw := readBody(t, resp); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /templates status = %d, want 201; body=%s", resp.StatusCode, raw)
	}

	resp = doJSON(t, http.MethodGet, "/templates/"+name, nil)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /templates/%s status = %d: %s", name, resp.StatusCode, raw)
	}

	// Verify cluster-scoped on apiserver: list returns it without ns.
	list, err := kubeC.Dynamic.Resource(gvrTemplates()).
		List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list templates: %v", err)
	}
	found := false
	for _, item := range list.Items {
		if item.GetName() == name {
			if item.GetNamespace() != "" {
				t.Errorf("template has unexpected namespace %q", item.GetNamespace())
			}
			found = true
		}
	}
	if !found {
		t.Errorf("template %s not found in cluster-scoped list", name)
	}
}

// TestResources_RejectsBadNamespace — a request with a namespace
// outside scope.AllowedNamespaces is rejected (resolveNS short-circuits
// with a forbidden response) before the resource reaches the cluster.
func TestResources_RejectsBadNamespace(t *testing.T) {
	request := gameServerEnv(t, secAuditSetup(t, kubeC))
	name := uniqueResourceName("bad")
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"templateRef": map[string]any{"name": "minecraft"}},
	}
	resp := request(http.MethodPost, "/servers?namespace=not-on-allowlist", body)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403, got %d; body=%s", resp.StatusCode, raw)
	}

	if _, err := kubeC.Dynamic.Resource(gvrServers()).
		Namespace("not-on-allowlist").
		Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("expected absent resource after forbidden request, got %v", err)
	}
}

// TestResources_GetMissingResource404 — GET on a name that doesn't
// exist returns the same 404 as a hidden resource.
func TestResources_GetMissingResource404(t *testing.T) {
	request := gameServerEnv(t, secAuditSetup(t, kubeC))
	name := uniqueResourceName("ghost")
	resp := request(http.MethodGet, "/servers/"+name, nil)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing got %d, want 404; body=%s", resp.StatusCode, raw)
	}
}

// TestResources_ListReturnsCreated — POST creates one, then LIST
// includes it.
func TestResources_ListReturnsCreated(t *testing.T) {
	request := gameServerEnv(t, secAuditSetup(t, kubeC))
	name := uniqueResourceName("listed")
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"templateRef": map[string]any{"name": "minecraft"}},
	}
	resp := request(http.MethodPost, "/servers", body)
	if raw := readBody(t, resp); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201; body=%s", resp.StatusCode, raw)
	}
	t.Cleanup(func() {
		_ = kubeC.Dynamic.Resource(gvrServers()).
			Namespace(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})

	resp = request(http.MethodGet, "/servers", nil)
	data := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("LIST status = %d", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(data), &raw); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	items, _ := raw["items"].([]any)
	found := false
	for _, it := range items {
		obj, _ := it.(map[string]any)
		md, _ := obj["metadata"].(map[string]any)
		if md["name"] == name {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("LIST response missing the created server %q", name)
	}
}

// ---------- helpers ----------

func gvrServers() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "gameservers"}
}

func gvrTemplates() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "gametemplates"}
}

func getDynamic(t *testing.T, gvr schema.GroupVersionResource, ns, name string) *unstructured.Unstructured {
	t.Helper()
	obj, err := kubeC.Dynamic.Resource(gvr).Namespace(ns).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("dynamic get %s/%s: %v", ns, name, err)
	}
	return obj
}

func doJSON(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, apiBase+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, path, err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return strings.TrimSpace(string(b))
}
