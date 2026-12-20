package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func openPanelSocket(t *testing.T, panelURL, path string) (context.Context, *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(panelURL, "http")+path, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return ctx, conn
}

func TestConsoleRechecksInputAndLiveOutputAtHandoff(t *testing.T) {
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	tmpl := streamTestTemplate()
	tmpl.Object["spec"] = map[string]any{"consoleMode": "rcon", "rcon": map[string]any{"protocol": "source"}}
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	store, authorize := logSession(t, reg, "local", `[{"action":"server.view"},{"action":"logs.live"},{"action":"console.send"}]`)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
VALUES('duty',42,'local','registration','gameplane-games','ns','logs.history','[]')`); err != nil {
		t.Fatal(err)
	}
	block := func(ctx context.Context, action string) {
		if _, err := store.DB.ExecContext(ctx, "UPDATE access_blocks SET action=? WHERE id='duty'", action); err != nil {
			t.Error(err)
		}
	}
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/v1/targets/gs-uid/console" {
			t.Errorf("unexpected console URI %s", r.URL.RequestURI())
		}
		if calls.Add(1) == 2 {
			block(r.Context(), "logs.live")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if err := conn.Write(r.Context(), websocket.MessageText, []byte("output")); err != nil {
			t.Error(err)
		}
	}))
	defer agent.Close()
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	r := chi.NewRouter()
	r.Get("/ws/servers/{name}/console", p.agentWS("/console"))
	handler := authorize(r)
	panel := httptest.NewServer(handler)
	defer panel.Close()
	const path = "/ws/servers/alpha/console?from=start&tail=200"
	ctx, conn := openPanelSocket(t, panel.URL, path)
	if _, data, err := conn.Read(ctx); err != nil || string(data) != "output" {
		t.Fatalf("history Block stopped authorized console: %q, %v", data, err)
	}
	_ = conn.CloseNow()
	ctx, conn = openPanelSocket(t, panel.URL, path)
	if _, data, err := conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation || len(data) != 0 {
		t.Fatalf("console disclosed %q after revocation, error %v", data, err)
	}
	for _, action := range []string{"logs.live", "console.send"} {
		block(t.Context(), action)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if rec.Code != http.StatusForbidden || calls.Load() != 2 {
			t.Errorf("blocked %s: status=%d upstream calls=%d", action, rec.Code, calls.Load())
		}
	}
}

func TestLiveLogDisconnectCancelsPendingAgentHandshake(t *testing.T) {
	opened, canceled := make(chan struct{}), make(chan struct{})
	agent := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(opened)
		<-r.Context().Done()
		close(canceled)
	}))
	defer agent.Close()
	defer agent.CloseClientConnections()
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	_, authorize := logSession(t, reg, "local", liveLogGrants)
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	r := chi.NewRouter()
	r.Get("/ws/servers/{name}/logs", p.agentWS("/logs/tail"))
	panel := httptest.NewServer(authorize(r))
	defer panel.Close()
	ctx, conn := openPanelSocket(t, panel.URL, "/ws/servers/alpha/logs?from=end")
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("agent handshake never opened")
	}
	_ = conn.CloseNow()
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("agent handshake outlived the disconnected log reader")
	}
}
