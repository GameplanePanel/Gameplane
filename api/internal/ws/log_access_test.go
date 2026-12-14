package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Exercise the real UID middleware and both upstreams. Return the exact
// parameters each upstream receives instead of relying on timing of appends.
func TestLogReplayRequiresHistory(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 42})
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,username,role) VALUES (42,'log-reader','viewer')")
	exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(42,'local',?,'alpha','registration','ns','gs-uid','[{"action":"server.view"},{"action":"logs.live"}]')`, scope.DefaultNamespace)

	pod := newPod("alpha-0", []string{"setup"}, false)
	client := fake.NewSimpleClientset(pod,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "ns"}})
	client.PrependReactor("get", "pods/log", func(a ktesting.Action) (bool, runtime.Object, error) {
		opts := a.(ktesting.GenericAction).GetValue().(*corev1.PodLogOptions)
		if opts.Timestamps {
			return true, &runtime.Unknown{Raw: []byte("2026-01-01T00:00:00Z stored " + opts.Container + "\n")}, nil
		}
		tail := "all"
		if opts.TailLines != nil {
			tail = strconv.FormatInt(*opts.TailLines, 10)
		}
		if !opts.Follow {
			t.Error("expected pod stream to follow live output")
		}
		return true, &runtime.Unknown{Raw: []byte(opts.Container + ":" + tail + "\n")}, nil
	})
	k := &kube.Client{Typed: client}
	reg := streamTestRegistry(k)
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(r.URL.RequestURI())); err != nil {
			t.Error(err)
		}
	}))
	defer agent.Close()
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	r := chi.NewRouter()
	r.Get("/ws/servers/{name}/logs", p.agentWS("/logs/tail"))
	mountPodLogs(r, reg)
	authorize := rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil)
	handler := authorize(r)
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		handler.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: 42})))
	}))
	defer panel.Close()
	get := func(path string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		if rec.Code != status {
			t.Fatalf("%s: %d %s, want %d", path, rec.Code, rec.Body, status)
		}
		return rec.Body.String()
	}
	check := func(path, want string) {
		t.Helper()
		dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		conn, resp, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(panel.URL, "http")+"/ws/servers/alpha/logs"+path, nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if _, frame, err := conn.Read(dialCtx); err != nil || string(frame) != want {
			t.Fatalf("logs%s: got %q (%v), want %q", path, frame, err, want)
		}
	}
	check("?from=start&tail=20000&tail=2", "/v1/targets/gs-uid/logs/live")
	check("/pod", "game:0\n")
	check("/pod?from=end", "game:0\n")
	check("/pod?from=start", "game:0\n")
	get("/servers/alpha/logs/pod/history", http.StatusForbidden)

	exec(`UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"logs.history"}]' WHERE user_id=42`)
	get("/ws/servers/alpha/logs", http.StatusForbidden)
	get("/ws/servers/alpha/logs/pod", http.StatusForbidden)
	if page := get("/servers/alpha/logs/pod/history", http.StatusOK); !strings.Contains(page, "stored game") || strings.Contains(page, `"before"`) {
		t.Fatalf("game history must end before setup: %s", page)
	}
	// A stored setup cursor must not reopen a container outside this scope.
	cursor := historyIdentity(pod, pod.Status.InitContainerStatuses[0]).encode()
	get("/servers/alpha/logs/pod/history?before="+cursor, http.StatusConflict)

	exec(`UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"logs.live"},{"action":"logs.history"}]' WHERE user_id=42`)
	check("?from=start&tail=12", "/v1/targets/gs-uid/logs/tail?from=start&tail=12")
	check("/pod", "game:all\n")
	check("/pod?from=end", "game:200\n")
	if err := store.SetClusterRoleBinding(ctx, nil, 42, "local", "viewer"); err != nil {
		t.Fatal(err)
	}
	check("/pod", "── setup ──\n")
	var stream context.Context
	authorize(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		stream = req.Context()
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/ws/servers/alpha/logs?tail=12", nil))
	valid := rbac.StreamGrantValidator(reg)
	if stream == nil || !valid(stream, 42) {
		t.Fatal("initial replay authorization failed")
	}
	exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('blocked',42,'local','registration',?,'ns','logs.history','[]')`, scope.DefaultNamespace)
	if valid(stream, 42) {
		t.Fatal("replay authorization survived a history Block")
	}
	check("?from=start&tail=100", "/v1/targets/gs-uid/logs/live")
	check("/pod?from=start", "game:0\n")
}
