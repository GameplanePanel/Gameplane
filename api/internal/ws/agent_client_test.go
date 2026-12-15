package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

// testAgentClient points an AgentClient at an httptest TLS server, standing
// in for the mTLS-dialed sidecar.
func testAgentClient(srv *httptest.Server) *AgentClient {
	return &AgentClient{
		transport: &directAgentTransport{
			http:   srv.Client(),
			hostFn: func(_, _ string) string { return strings.TrimPrefix(srv.URL, "https://") },
		},
	}
}

func TestAgentClientGetJSON(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mods" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("accept = %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"name":"a.jar","size":3}]`))
	}))
	defer srv.Close()

	var out []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if err := testAgentClient(srv).GetJSON(context.Background(), "gs", "ns", "/mods", &out); err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	if len(out) != 1 || out[0].Name != "a.jar" || out[0].Size != 3 {
		t.Fatalf("out = %+v", out)
	}
}

func TestAgentClientGetJSON_UpstreamStatus(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer srv.Close()
	var out any
	if err := testAgentClient(srv).GetJSON(context.Background(), "gs", "ns", "/mods", &out); err == nil {
		t.Fatal("want error on non-200")
	}
}

func TestAgentClientGetJSON_BadBody(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	var out any
	if err := testAgentClient(srv).GetJSON(context.Background(), "gs", "ns", "/mods", &out); err == nil {
		t.Fatal("want decode error")
	}
}

func TestNewAgentClient_MissingMaterial(t *testing.T) {
	if _, err := NewAgentClient("", "", ""); err == nil {
		t.Fatal("want error when mTLS material is missing")
	}
}

func TestAgentClientRejectsIncompleteOrAmbiguousManifest(t *testing.T) {
	for _, data := range []string{`[] []`, `[{"name":"a.jar","Name":"b.jar"}]`, "[]" + strings.Repeat(" ", agentRespCap)} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(data))
		}))
		var out []any
		err := testAgentClient(srv).GetJSON(t.Context(), "gs", "ns", "/mods", &out)
		srv.Close()
		if err == nil {
			t.Fatal("accepted ambiguous or oversized manifest")
		}
	}
}

func TestScopedModpackReadsSendFilePolicyAndRecheckBeforeReturning(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx, store, _, reg := newGameRouteFixture(t, map[string]any{"capabilities": map[string]any{"mods": map[string]any{"path": "mods"}}},
		`[{"action":"server.view"},{"action":"content.view"},{"action":"files.read","selectors":[{"path":"list.txt","mode":"exact"}]}]`)
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := sa.DecodeFilePolicy(r.Header.Get(sa.FilePolicyHeader))
		if r.URL.Path != "/v1/targets/gs-uid/scoped/files/read" || r.URL.Query().Get("path") != "list.txt" || err != nil || p.UID != "gs-uid" || !p.Allows("files.read", "list.txt") || p.Allows("files.read", "other.txt") {
			t.Errorf("unscoped read %s policy %#v %v", r.URL, p, err)
			http.NotFound(w, r)
			return
		}
		switch calls.Add(1) {
		case 1:
			http.NotFound(w, r)
			return
		case 3:
			if _, err := store.DB.ExecContext(r.Context(), `UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"content.view"}]' WHERE user_id=42`); err != nil {
				t.Error(err)
			}
		}
		_, _ = w.Write([]byte("private file"))
	}))
	defer agent.Close()
	client := testAgentClient(agent)
	router := chi.NewRouter()
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	router.Get("/servers/{name}/modpack", func(w http.ResponseWriter, r *http.Request) {
		data, err := client.ReadFileForCluster(r.Context(), "local", "alpha", ns, r.URL.Query().Get("path"), 1024)
		if err != nil {
			if len(data) != 0 {
				t.Error("read returned unauthorized data")
			}
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write(data)
	})
	for i, tc := range []struct {
		path      string
		status    int
		contacted int32
	}{
		{"other.txt", 403, 0}, {"list.txt", 403, 1}, {"list.txt", 200, 2}, {"list.txt", 403, 3}, {"list.txt", 403, 3},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/alpha/modpack?path="+tc.path, nil))
		if rec.Code != tc.status || calls.Load() != tc.contacted || (rec.Body.String() == "private file") != (tc.status == 200) {
			t.Fatalf("step %d got %d %s requests %d", i, rec.Code, rec.Body, calls.Load())
		}
	}
}

func TestAdoptionManifestReadRefusesReplacedAgent(t *testing.T) {
	_, _, _, reg := newGameRouteFixture(t, map[string]any{}, `[]`)
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/targets/gs-uid/files/read" {
			t.Errorf("wrong adoption path %s", r.URL)
		}
		_, _ = w.Write([]byte("valid"))
	}))
	defer srv.Close()
	c := testAgentClient(srv)
	c.gateway = &agentGatewayResolver{registry: reg}
	for _, uid := range []string{"previous", "", "gs-uid"} {
		data, err := c.ReadFileForUID(t.Context(), "local", "alpha", scope.DefaultNamespace, uid, "manifest", 1024)
		if (err == nil) != (uid == "gs-uid") || (string(data) == "valid") != (uid == "gs-uid") {
			t.Fatalf("uid %q got %q %v", uid, data, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("%d requests", calls.Load())
	}
}
