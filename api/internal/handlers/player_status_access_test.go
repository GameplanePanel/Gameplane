package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func countedServer(t *testing.T) (*access.Runtime, *auth.User, *unstructured.Unstructured, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	rt, user, k, gs := contentTestPlacement(t)
	gs.Object["status"] = map[string]any{"phase": "Running", "agent": map[string]any{
		"lastHeartbeat": time.Now().UTC().Format(time.RFC3339), "playersOnline": int64(7), "playersMax": int64(41),
	}}
	updated, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return rt, user, updated, k.Dynamic.(*dynamicfake.FakeDynamicClient)
}

func TestPlayerCountsFollowBlocksOnEveryServerProjection(t *testing.T) {
	rt, user, gs, client := countedServer(t)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	MountFleet(r, rt.Registry, rt.Store)
	MountOwnership(r, rt.Registry, rt.Store)
	MountEvents(r, rt.Registry)
	assertCount := func(body string, want bool) {
		t.Helper()
		var frame struct {
			Object json.RawMessage
			Items  []struct{ Resource json.RawMessage }
		}
		raw := []byte(strings.TrimPrefix(body, "data: "))
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Object != nil {
			raw = frame.Object
		} else if frame.Items != nil {
			if len(frame.Items) != 1 {
				t.Fatalf("unexpected rows: %s", body)
			}
			raw = frame.Items[0].Resource
			if raw == nil {
				var collection struct{ Items []json.RawMessage }
				if err := json.Unmarshal([]byte(body), &collection); err != nil {
					t.Fatal(err)
				}
				raw = collection.Items[0]
			}
		}
		var row struct {
			Metadata struct{ Name, UID string }
			Status   struct{ Agent map[string]json.RawMessage }
		}
		if err := json.Unmarshal(raw, &row); err != nil || row.Metadata.Name != "arena" || row.Metadata.UID != "server-uid" {
			t.Fatalf("wrong server: %s (%v)", body, err)
		}
		for key, value := range map[string]string{"playersOnline": "7", "playersMax": "41"} {
			got, found := row.Status.Agent[key]
			if found != want || want && string(got) != value {
				t.Fatalf("%s visible=%v: %s", key, want, body)
			}
		}
	}
	check := func(want bool) {
		t.Helper()
		for _, path := range []string{"/servers/arena", "/servers", "/fleet/servers?cluster=local", "/users/me/servers", "/servers/arena/access"} {
			rec := doWithUser(t, r, http.MethodGet, path, nil, user)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
			}
			if path == "/servers/arena/access" {
				var out struct{ AvailableActions []string }
				if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !slices.Contains(out.AvailableActions, "server.view") || slices.Contains(out.AvailableActions, "players.count") != want {
					t.Fatalf("access preview count=%v: %s", want, rec.Body)
				}
				continue
			}
			assertCount(rec.Body.String(), want)
		}
	}
	block := func(action string) {
		t.Helper()
		if err := blockContentAction(t.Context(), rt, user.ID, action); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	block("power.restart") // A limited projection must still include an authorized count.
	check(true)
	frames := watch.NewFakeWithChanSize(2, false)
	frames.Add(gs.DeepCopy())
	frames.Modify(gs.DeepCopy())
	frames.Stop()
	client.PrependWatchReactor("*", func(a clienttesting.Action) (bool, watch.Interface, error) {
		if a.GetResource() == kube.GVRs["servers"] {
			return true, frames, nil
		}
		return true, watch.NewEmptyWatch(), nil
	})
	w := &deleteOnFlush{ResponseRecorder: httptest.NewRecorder(), afterFirst: func() { block("players.count") }}
	r.ServeHTTP(w, httptest.NewRequestWithContext(auth.WithUser(t.Context(), user), http.MethodGet, "/events", nil))
	parts := strings.Split(strings.TrimSpace(w.Body.String()), "\n\n")
	if w.Code != 200 || len(parts) != 2 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	assertCount(parts[0], true)
	assertCount(parts[1], false)
	check(false)
}

func TestServerDetailRechecksAuthorityAfterLookup(t *testing.T) {
	rt, user, _, client := countedServer(t)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	armed, switched := false, false
	client.PrependReactor("get", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
		if armed && !switched {
			switched = true
			if err := blockContentAction(t.Context(), rt, user.ID, "server.view"); err != nil {
				t.Fatal(err)
			}
		}
		return false, nil, nil
	})
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			armed = true
			next.ServeHTTP(w, req)
		})
	})
	MountResources(r, rt.Registry, rt.Store)
	got := doWithUser(t, r, http.MethodGet, "/servers/arena", nil, user)
	if !switched || got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), "playersOnline") || strings.Contains(got.Body.String(), "server-uid") {
		t.Fatalf("blocked while reading: switched=%v status=%d %s", switched, got.Code, got.Body)
	}
}

func TestServerProjectionUsesOnlyTheAuthorizedTemplate(t *testing.T) {
	rt, user, gs, client := countedServer(t)
	ctx := auth.WithUser(t.Context(), user)
	templates := client.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(ctx, "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedSlice(tmpl.Object, []any{map[string]any{"name": "password", "type": "password"}}, "spec", "configSchema"); err != nil {
		t.Fatal(err)
	}
	if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(gs.Object, "private-value", "spec", "config", "password"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	b, ok := evaluateServer(ctx, rt, user.ID, "local", gs.GetNamespace(), gs)
	if !ok || !b.Snapshot.FullBaselineRead() || b.Server.ContentTemplate() == nil {
		t.Fatal("missing broad read or template")
	}
	unstructured.RemoveNestedField(tmpl.Object, "spec", "configSchema")
	if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	got := projectCurrentServer(ctx, b)
	if value, _, _ := unstructured.NestedString(got.Object, "spec", "config", "password"); value != configRedactedMarker {
		t.Fatal("changed schema exposed previously protected value")
	}
	if err := templates.Delete(ctx, "game", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	missing, ok := evaluateServer(ctx, rt, user.ID, "local", gs.GetNamespace(), gs)
	if !ok || missing.Server.ContentTemplate() != nil {
		t.Fatal("missing template must retain the server's basic view")
	}
	output := projectCurrentServer(ctx, missing)
	for _, key := range []string{"playersOnline", "playersMax"} {
		if _, found, _ := unstructured.NestedFieldNoCopy(output.Object, "status", "agent", key); found {
			t.Errorf("%s exposed without an available player projection", key)
		}
	}
}
