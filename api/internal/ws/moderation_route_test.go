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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func newGameRouteFixture(t *testing.T, spec map[string]any, grants string) (context.Context, *db.Store, *kube.Client, *kube.Registry) {
	t.Helper()
	const ns = scope.DefaultNamespace
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 42})
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO users(id,username,role) VALUES(42,'moderator','viewer')"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
        VALUES(42,'local',?,'alpha','registration','ns','gs-uid',?)`, ns, grants); err != nil {
		t.Fatal(err)
	}

	k := newActionsFakeClient(t, spec)
	gs, err := k.GetServer(ctx, ns, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	gs.SetUID("gs-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	k.Typed = fake.NewClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "ns"}})
	reg := kube.NewRegistry("local")
	reg.Set("local", k)
	return ctx, store, k, reg
}

func TestPlayerRoutesRequireFreshRosterAndRecheckBeforeDispatch(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx, store, k, reg := newGameRouteFixture(t, map[string]any{"rcon": map[string]any{"protocol": "source"}, "capabilities": map[string]any{"players": map[string]any{
		"kick": "kick {{.Name}}", "ban": "ban {{.Name}}", "banList": map[string]any{"command": "banlist"},
	}}}, `[{"action":"server.view"},{"action":"players.roster"},{"action":"players.kick"}]`)
	var old, block, withdraw atomic.Bool
	var kicks, reads atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/targets/gs-uid/scoped/players":
			if r.URL.Query().Has("projection") {
				t.Error("downstream received the panel projection selector")
			}
			if old.Load() {
				http.NotFound(w, r)
				return
			}
			if block.Swap(false) {
				if _, err := store.DB.ExecContext(r.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
                    VALUES('kick',42,'local','registration',?,'ns','alpha','gs-uid','players.kick','[]')`, ns); err != nil {
					t.Error(err)
				}
			}
			if withdraw.Swap(false) {
				if _, err := store.DB.ExecContext(r.Context(), `UPDATE server_access_memberships SET grants='[{"action":"server.view"}]' WHERE user_id=42`); err != nil {
					t.Error(err)
				}
			}
			_, _ = io.WriteString(w, `{"online":1,"players":["Alex"],"fresh":true,"capabilities":{"kick":true,"ban":true}}`)
		case "/v1/targets/gs-uid/players":
			reads.Add(1)
			_, _ = io.WriteString(w, `{"online":1,"players":["Alex"],"capabilities":{"kick":true,"ban":true}}`)
		case "/v1/targets/gs-uid/players/kick":
			var got moderationRequest
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&got) != nil || got.Name != "Alex" || got.Target != "" {
				t.Errorf("wrong kick %s %#v", r.Method, got)
			}
			kicks.Add(1)
			_, _ = io.WriteString(w, `{"ok":true,"raw":"secret"}`)
		default:
			t.Errorf("unexpected agent route %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer agent.Close()
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	r.Get("/servers/{name}/players", p.gameHTTP("/players"))
	r.Post("/servers/{name}/players/kick", p.gameHTTP("/players/kick"))
	call := func(method, path, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, "/servers/alpha/players"+path, strings.NewReader(body)))
		if rec.Code != status || strings.Contains(rec.Body.String(), "secret") {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	for _, legacy := range []bool{true, false} {
		old.Store(legacy)
		var roster rosterSnapshot
		body := call("GET", "", "", 200)
		if err := json.Unmarshal([]byte(body), &roster); err != nil || len(roster.Entries) != 1 || roster.Capabilities["kick"] == legacy || roster.Capabilities["ban"] || roster.Online != nil {
			t.Fatalf("legacy=%v roster %s", legacy, body)
		}
		if legacy {
			call("POST", "/kick", `{"name":"Alex"}`, 403)
			if reads.Load() != 1 {
				t.Fatal("dispatch retried through cached roster")
			}
			continue
		}
		call("POST", "/kick", `{"name":"Other","Name":"Alex"}`, 400)
		target := roster.Entries[0].Targets["players.kick"]
		if target == "" {
			t.Fatal("authorized moderator received no reference")
		}
		payload, err := json.Marshal(moderationRequest{Target: target})
		if err != nil {
			t.Fatal(err)
		}
		call("POST", "/kick", string(payload), 200)
		block.Store(true)
		call("POST", "/kick", string(payload), 403)
	}
	if kicks.Load() != 1 {
		t.Fatalf("dispatched %d kicks", kicks.Load())
	}
	const projection = "?projection=capabilities"
	call("GET", projection, "", 403)
	if _, err := store.DB.ExecContext(ctx, `UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"players.bans"},{"action":"players.ban"}]' WHERE user_id=42`); err != nil {
		t.Fatal(err)
	}
	call("GET", "", "", 403)
	call("GET", projection+"&projection=other", "", 400)
	for _, legacy := range []bool{true, false} {
		old.Store(legacy)
		want := `{"capabilities":{"ban":true}}`
		if legacy {
			want = `{"capabilities":{}}`
		}
		if got := strings.TrimSpace(call("GET", projection, "", 200)); got != want {
			t.Fatalf("legacy=%v capabilities-only projection %s", legacy, got)
		}
	}
	if reads.Load() != 1 {
		t.Fatal("capabilities probe retried through cached roster")
	}
	withdraw.Store(true)
	call("GET", projection, "", 403)
}
