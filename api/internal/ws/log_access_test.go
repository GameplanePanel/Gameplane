package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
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

func TestPodLogStreamRejectsReplacementDuringOpen(t *testing.T) {
	for _, query := range []string{"?from=end", "?from=start"} {
		t.Run(query, func(t *testing.T) {
			pod := newPod("alpha-0", nil, false)
			client := fake.NewSimpleClientset(pod)
			var opened atomic.Bool
			client.PrependReactor("get", "pods/log", func(ktesting.Action) (bool, runtime.Object, error) {
				opened.Store(true)
				return true, &runtime.Unknown{Raw: []byte("private replacement output\n")}, nil
			})
			client.PrependReactor("get", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
				if a.GetSubresource() != "" || !opened.Load() {
					return false, nil, nil
				}
				replacement := pod.DeepCopy()
				replacement.UID = "replacement"
				return true, replacement, nil
			})
			out, err := dialPodLogs(t, &kube.Client{Typed: client}, query)
			if err != nil || !opened.Load() || out != "" {
				t.Fatalf("opened=%t output=%q error=%v", opened.Load(), out, err)
			}
		})
	}
}

// Bind a real browser session to a registered placement. Empty grants
// select the panel Viewer, whose baseline includes setup containers.
func logSession(t *testing.T, reg *kube.Registry, cluster, grants string) (*db.Store, func(http.Handler) http.Handler) {
	t.Helper()
	ctx := t.Context()
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	srv, err := rt.Resolve(ctx, cluster, scope.DefaultNamespace, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	role := "@assigned-servers-only"
	if grants == "" {
		role = "viewer"
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO users(id,username,role) VALUES (42,'log-reader',?)", role); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, 42, scope.DefaultCluster, role); err != nil {
		t.Fatal(err)
	}
	if grants != "" {
		s := srv.Target
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
VALUES(42,?,?,?,?,?,?,?)`, s.Cluster, s.Namespace, s.Name, s.RegistrationUID, s.NamespaceUID, s.UID, grants); err != nil {
			t.Fatal(err)
		}
	}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	token, csrf, err := sessions.Create(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	recheck := sessions.RevalidateStreams(func(*http.Request) bool { return true }, 2500*time.Millisecond, rbac.StreamGrantValidator(reg))
	authorize := rbac.MiddlewareWithServerAccess(rt, nil)
	return store, func(next http.Handler) http.Handler {
		h := sessions.Authenticate(authorize(recheck(next)))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			r.Header.Set("X-Gameplane-CSRF", csrf)
			h.ServeHTTP(w, r)
		})
	}
}

const liveLogGrants = `[{"action":"server.view"},{"action":"logs.live"}]`

// Return the exact parameters each upstream receives instead of relying
// on the timing of new appends.
func TestLogReplayRequiresHistory(t *testing.T) {
	ctx := t.Context()
	pod := newPod("alpha-0", []string{"setup"}, false)
	client := fake.NewSimpleClientset(pod)
	k := &kube.Client{Typed: client}
	reg := streamTestRegistry(k)
	store, authorize := logSession(t, reg, "local", liveLogGrants)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	var revokeAtOpen, blockHistory, blockSetup atomic.Bool
	revoke := func() {
		if revokeAtOpen.Swap(false) {
			if _, err := store.DB.ExecContext(ctx, "UPDATE access_blocks SET action='logs.live' WHERE id='blocked'"); err != nil {
				t.Error(err)
			}
		}
	}
	client.PrependReactor("get", "pods/log", func(a ktesting.Action) (bool, runtime.Object, error) {
		revoke()
		opts := a.(ktesting.GenericAction).GetValue().(*corev1.PodLogOptions)
		if opts.Timestamps {
			if blockHistory.Swap(false) || blockSetup.Swap(false) {
				// Losing the baseline view alone must close the setup page,
				// even if a direct logs.history grant still covers game output.
				action := "logs.history"
				if opts.Container == "setup" {
					action = "logs.live"
				}
				exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
					VALUES('page',42,'local','registration',?,'ns',?,'[]')`, scope.DefaultNamespace, action)
			}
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
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		revoke()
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
	handler := authorize(r)
	panel := httptest.NewServer(handler)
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
		dialCtx, conn := openPanelSocket(t, panel.URL, "/ws/servers/alpha/logs"+path)
		defer conn.CloseNow()
		_, frame, err := conn.Read(dialCtx)
		if want == "" {
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation || len(frame) != 0 {
				t.Fatalf("revoked logs%s leaked %q or failed to close: %v", path, frame, err)
			}
			return
		}
		if err != nil || string(frame) != want {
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
	blockHistory.Store(true)
	if page := get("/servers/alpha/logs/pod/history", http.StatusForbidden); blockHistory.Load() || strings.Contains(page, "stored") {
		t.Fatalf("revoked game history returned %s", page)
	}
	exec("DELETE FROM access_blocks WHERE id='page'")

	exec(`UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"logs.live"},{"action":"logs.history"}]' WHERE user_id=42`)
	check("?from=start&tail=12", "/v1/targets/gs-uid/logs/tail?from=start&tail=12")
	check("/pod", "game:all\n")
	check("/pod?from=end", "game:200\n")
	exec("UPDATE users SET role='viewer' WHERE id=42")
	if err := store.SetClusterRoleBinding(ctx, nil, 42, "local", "viewer"); err != nil {
		t.Fatal(err)
	}
	check("/pod", "── setup ──\n")
	setup := "/servers/alpha/logs/pod/history?before=" + cursor
	if page := get(setup, http.StatusOK); !strings.Contains(page, "stored setup") {
		t.Fatalf("baseline reader lost setup output: %s", page)
	}
	blockSetup.Store(true)
	if page := get(setup, http.StatusForbidden); blockSetup.Load() || strings.Contains(page, "stored") {
		t.Fatalf("revoked setup history returned %s", page)
	}
	if page := get("/servers/alpha/logs/pod/history", http.StatusOK); !strings.Contains(page, "stored game") || strings.Contains(page, "before") {
		t.Fatalf("scoped history after losing setup access: %s", page)
	}
	exec("DELETE FROM access_blocks WHERE id='page'")
	valid := rbac.StreamGrantValidator(reg)
	var streams []context.Context
	for _, path := range []string{"?tail=12", "?from=end", "/pod?from=end", "/pod?from=start"} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/ws/servers/alpha/logs"+path, nil)
		var stream context.Context
		authorize(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			stream = context.WithoutCancel(r.Context())
		})).ServeHTTP(httptest.NewRecorder(), req)
		if stream == nil || !rbac.LogReplayAllowed(stream) || !valid(stream, 42) {
			t.Fatalf("initial replay authorization failed for %s", path)
		}
		streams = append(streams, stream)
	}
	exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('blocked',42,'local','registration',?,'ns','logs.history','[]')`, scope.DefaultNamespace)
	for _, stream := range streams {
		if valid(stream, 42) {
			t.Fatal("replay authorization survived a history Block")
		}
	}
	check("?from=start&tail=100", "/v1/targets/gs-uid/logs/live")
	check("?from=end&tail=100", "/v1/targets/gs-uid/logs/live")
	check("/pod?from=start", "game:0\n")
	check("/pod?from=end&tail=100", "game:0\n")
	for _, path := range []string{"?from=start&tail=100", "/pod?from=start&tail=100"} {
		revokeAtOpen.Store(true)
		check(path, "")
		exec("UPDATE access_blocks SET action='logs.history' WHERE id='blocked'")
	}
}

func TestLiveOnlyLogsNeverRetryLegacyUpstreams(t *testing.T) {
	for _, route := range []string{"agent", "gateway"} {
		t.Run(route, func(t *testing.T) {
			var calls atomic.Int32
			cluster, want := "local", "/v1/targets/gs-uid/logs/live"
			if route == "gateway" {
				cluster = "remote"
				want = "/v1/clusters/remote/namespaces/gameplane-games/servers/alpha/uids/remote-uid/logs/live"
			}
			old := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.RequestURI() != want {
					t.Errorf("legacy fallback or replay query: %s", r.URL.RequestURI())
				}
				http.NotFound(w, r)
			})
			p := &proxy{k: &kube.Client{}}
			reg := streamTestRegistry(p.k)
			if route == "gateway" {
				p.gateway = durationGatewayResolver(t, old)
				reg = p.gateway.registry
				p.k = reg.Default()
			} else {
				agent := httptest.NewTLSServer(old)
				defer agent.Close()
				p.transport = testDirectTransport(agent)
			}
			_, authorize := logSession(t, reg, cluster, liveLogGrants)
			r := chi.NewRouter()
			r.Get("/ws/servers/{name}/logs", p.agentWS("/logs/tail"))
			panel := httptest.NewServer(authorize(r))
			defer panel.Close()
			ctx, conn := openPanelSocket(t, panel.URL, "/ws/servers/alpha/logs?from=start&tail=20&cluster="+cluster)
			_, frame, err := conn.Read(ctx)
			if err != nil || string(frame) != `{"kind":"err","body":"agent unreachable"}` || calls.Load() != 1 {
				t.Fatalf("frame=%q calls=%d err=%v", frame, calls.Load(), err)
			}
		})
	}
}
