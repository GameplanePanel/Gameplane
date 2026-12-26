package ws

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestContentRoutesRequireScopedAgentAndCurrentIntent(t *testing.T) {
	ctx, store, k, reg := newGameRouteFixture(t, map[string]any{
		"image": "game",
		"capabilities": map[string]any{"mods": map[string]any{
			"path":     "mods",
			"install":  map[string]any{"allowedHosts": []any{"example.com"}},
			"registry": map[string]any{"providers": []any{map[string]any{"provider": "source"}}},
		}},
	}, `[{"action":"server.view"},{"action":"content.view"},{"action":"content.browse"},{"action":"content.install"},{"action":"content.update"},{"action":"content.installUrl"},{"action":"content.upload"},{"action":"content.remove"}]`)
	const scoped = "/v1/targets/gs-uid/scoped/content/v1/mods"
	const response = `{"name":"approved.jar","size":4,"meta":{"provider":"source","sourceUrl":"secret"}}`
	var old, block atomic.Bool
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if old.Load() {
			if !strings.HasPrefix(r.URL.Path, scoped) {
				t.Errorf("retried through older agent operation %s", r.URL)
			}
			http.Error(w, "secret", http.StatusNotFound)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + scoped:
			_, _ = io.WriteString(w, "["+response+"]")
		case "DELETE " + scoped:
			if r.URL.Query().Get("name") != "old.jar" {
				t.Errorf("wrong removal target %v", r.URL)
			}
			w.WriteHeader(http.StatusNoContent)
		case "POST " + scoped + "/upload":
			_, _ = io.WriteString(w, response)
		case "POST " + scoped + "/install":
			var body installInput
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.URL != "https://example.com/approved.jar" {
				t.Errorf("wrong selected URL %#v", body)
			}
			if body.Meta == nil && body.Intent != "url" || body.Meta != nil && (body.Intent != "install" || body.Name != "approved.jar" || body.Meta.ProjectName != "") {
				t.Errorf("wrong intent or trusted client metadata %#v", body)
			}
			_, _ = io.WriteString(w, response)
		default:
			t.Errorf("unexpected agent operation %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer agent.Close()
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	p.resolveContent = func(ctx context.Context, s access.Server, provider, project, version, artifact string) (access.ContentFile, error) {
		if s.Target.UID != "gs-uid" || provider != "source" || project != "project" || version != "v1" || artifact != "" {
			t.Errorf("wrong catalog selection %s %s %s %s", provider, project, version, artifact)
		}
		if block.Swap(false) {
			if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
    VALUES('install',42,'local','registration',?,'ns','alpha','gs-uid','content.install','[]')`, scope.DefaultNamespace); err != nil {
				t.Error(err)
			}
		}
		return access.ContentFile{Name: "approved.jar", URL: "https://example.com/approved.jar"}, nil
	}
	router := chi.NewRouter()
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	router.Get("/servers/{name}/mods", p.contentHTTP("/mods"))
	router.Delete("/servers/{name}/mods", p.contentHTTP("/mods"))
	router.Post("/servers/{name}/mods/install", p.contentHTTP("/mods/install"))
	router.Post("/servers/{name}/mods/upload", p.contentHTTP("/mods/upload"))
	call := func(method, suffix, body string, status int) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, "/servers/alpha/mods"+suffix, strings.NewReader(body)))
		if rec.Code != status || strings.Contains(rec.Body.String(), "secret") || status == 200 && !strings.Contains(rec.Body.String(), "approved.jar") {
			t.Fatalf("%s %s: %d %s", method, suffix, rec.Code, rec.Body)
		}
	}
	const approved = `{"meta":{"provider":"source","projectId":"project","versionId":"v1","projectName":"forged"}}`
	old.Store(true)
	call("GET", "", "", 404)
	call("DELETE", "?name=old.jar", "", 404)
	call("POST", "/upload", "file", 404)
	call("POST", "/install", approved, 404)
	old.Store(false)
	call("GET", "", "", 200)
	call("DELETE", "?name=old.jar", "", 204)
	call("POST", "/upload", "file", 200)
	call("POST", "/install", approved, 200)
	call("POST", "/install", `{"url":"https://example.com/approved.jar"}`, 200)
	if calls.Load() != 9 {
		t.Fatalf("expected exactly nine calls, got %d", calls.Load())
	}
	call("GET", "?expectedUID=replaced", "", 404)
	call("DELETE", "?name=old.jar&name=other.jar", "", 400)
	call("POST", "/install", `{"url":"a","URL":"b"}`, 400)
	call("POST", "/install", `null`, 400)
	call("POST", "/install", `{"url":"a","intent":"update"}`, 400)
	call("POST", "/install", approved+strings.Repeat(" ", 4096), 400)
	block.Store(true)
	call("POST", "/install", approved, 403)
	if calls.Load() != 9 || block.Load() {
		t.Fatal("missing provider verification or dispatch after block")
	}
}

func TestContentDispatchRefusesReplacementTemplate(t *testing.T) {
	if rbac.BindContentIntent(t.Context(), "content.install") {
		t.Fatal("bound an install without route admission")
	}
	for _, tc := range []struct{ method, suffix string }{
		{"GET", ""}, {"DELETE", "?name=file.jar"}, {"POST", "/upload"}, {"POST", "/install"},
	} {
		t.Run(tc.method+tc.suffix, func(t *testing.T) {
			ctx, store, k, reg := newGameRouteFixture(t, map[string]any{
				"image": "game",
				"capabilities": map[string]any{"mods": map[string]any{
					"path": "mods", "install": map[string]any{"allowedHosts": []any{"example.com"}},
				}},
			}, `[{"action":"server.view"},{"action":"content.view"},{"action":"content.remove"},{"action":"content.upload"},{"action":"content.installUrl"}]`)
			transport := &recordingAgentTransport{}
			p := &proxy{k: k, transport: transport}
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
			dispatched := false
			path, _, _ := strings.Cut("/mods"+tc.suffix, "?")
			r.MethodFunc(tc.method, "/servers/{name}"+path, func(w http.ResponseWriter, req *http.Request) {
				templates := k.Dynamic.Resource(kube.GVRs["templates"])
				original, err := templates.Get(ctx, "tmplx", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				original.SetUID("replacement")
				if _, err := templates.Update(ctx, original, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				dispatched = true
				p.contentHTTP(path)(w, req)
			})
			rr := httptest.NewRecorder()
			body := strings.NewReader(`{"url":"https://example.com/file.jar"}`)
			r.ServeHTTP(rr, httptest.NewRequestWithContext(ctx, tc.method, "/servers/alpha/mods"+tc.suffix, body))
			if !dispatched || rr.Code != http.StatusForbidden || transport.operation.path != "" {
				t.Fatalf("dispatched=%t, status=%d, agent path=%s", dispatched, rr.Code, transport.operation.path)
			}
		})
	}
}
