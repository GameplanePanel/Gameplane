package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// nonFlushingWriter is an http.ResponseWriter that does NOT implement
// http.Flusher, used to deterministically hit the 500 branch in
// eventsHandler. (httptest.ResponseRecorder implements Flusher, so it
// would route into the streaming path.)
type nonFlushingWriter struct {
	header http.Header
	code   int
}

func (n *nonFlushingWriter) Header() http.Header         { return n.header }
func (n *nonFlushingWriter) Write(b []byte) (int, error) { return len(b), nil }
func (n *nonFlushingWriter) WriteHeader(c int)           { n.code = c }

// Force every test frame through the browser's admission and revalidation
// path. A long interval makes the handoff and per-frame checks deterministic.
func eventSessionRouter(t *testing.T, rt *access.Runtime, userID int64) http.Handler {
	t.Helper()
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	token, _, err := sessions.Create(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil),
		sessions.RevalidateStreams(func(*http.Request) bool { return true }, time.Hour, rbac.StreamGrantValidator(rt.Registry)))
	MountEvents(r, rt.Registry)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		r.ServeHTTP(w, req)
	})
}

func eventFixture(t *testing.T, reg *kube.Registry, caller *auth.User) http.Handler {
	t.Helper()
	rt := fleetTestRuntime(t, reg)
	seedFleetActor(t, rt, caller)
	return eventSessionRouter(t, rt, caller.ID)
}

func TestEvents_StreamingUnsupported(t *testing.T) {
	r := eventFixture(t, clusterTestRegistry(fleetTestClient()), testAdminUser())
	w := &nonFlushingWriter{header: http.Header{}}
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/events", nil))
	if w.code != http.StatusInternalServerError {
		t.Fatalf("got %d", w.code)
	}
}

func TestEvents_RejectsForbiddenNamespace(t *testing.T) {
	r := eventFixture(t, clusterTestRegistry(fleetTestClient()), testAdminUser())
	forbidden := do(t, r, "GET", "/events?namespace=forbidden", nil)
	missing := do(t, r, "GET", "/events?cluster=absent", nil)
	if forbidden.Code != http.StatusBadRequest || forbidden.Body.String() != missing.Body.String() {
		t.Fatalf("forbidden namespace disclosed its status: %d %s", forbidden.Code, forbidden.Body)
	}
}

func TestEventsRequireScopeAndStreamMiddlewareInOrder(t *testing.T) {
	k := fleetTestClient()
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	user := workloadTestActor(t, rt.Store, "event-admin", "admin")
	sessions := auth.NewSessionStore(rt.Store)
	token, _, err := sessions.Create(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	opened := false
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(ktesting.Action) (bool, watch.Interface, error) {
		opened = true
		return true, watch.NewEmptyWatch(), nil
	})
	admit := rbac.MiddlewareWithServerAccess(rt, nil)
	stream := sessions.RevalidateStreams(func(*http.Request) bool { return true }, time.Hour, rbac.StreamGrantValidator(rt.Registry))
	raw := eventsHandler(rt.Registry)
	for name, handler := range map[string]http.Handler{
		"legacy": raw, "session without admission": stream(raw), "admission without timer": admit(raw),
		"timer before admission": stream(admit(raw)),
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/events", nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		w := httptest.NewRecorder()
		sessions.Authenticate(handler).ServeHTTP(w, req)
		if w.Code != http.StatusForbidden || opened {
			t.Fatalf("%s opened a watch or returned HTTP %d", name, w.Code)
		}
	}
}

// A closed watch on one kind must end the stream so the client reconnects,
// instead of leaving that kind unwatched until the other watches finish.
func TestEvents_EndsStreamWhenOneWatchCloses(t *testing.T) {
	k, rows := eventObjects()
	type opened struct {
		resource string
		fw       *watch.FakeWatcher
	}
	watches := make(chan opened, 16)
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a ktesting.Action) (bool, watch.Interface, error) {
		res := a.GetResource().Resource
		fw := watch.NewFakeWithChanSize(1, false)
		if row := rows[res]; row != nil {
			fw.Add(row.DeepCopy())
		}
		watches <- opened{res, fw}
		return true, fw, nil
	})
	r := eventFixture(t, clusterTestRegistry(k), testAdminUser())
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- do(t, r, "GET", "/events", nil) }()

	servers := kube.GVRs["servers"].Resource
	fakes := map[string]*watch.FakeWatcher{}
	deadline := time.After(10 * time.Second)
	for fakes[servers] == nil || len(fakes) < 2 {
		select {
		case w := <-watches:
			fakes[w.resource] = w.fw
		case <-deadline:
			t.Fatalf("watches opened: %d, want servers and at least one other kind", len(fakes))
		}
	}
	fakes[servers].Stop()

	select {
	case w := <-done:
		if w.Code != http.StatusOK {
			t.Fatalf("stream returned HTTP %d", w.Code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("stream stayed open after the servers watch closed")
	}
}
