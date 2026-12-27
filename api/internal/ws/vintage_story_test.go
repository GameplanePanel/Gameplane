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
	"github.com/GameplanePanel/gameplane/gameaction"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestVintageStoryPlayerCountProjection(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"ok":true,"raw":"Players online: 0 / 7"}`, "Players online: 0 / 7"},
		{`{"ok":true,"raw":"private\r\n  Players online: 12 / 100\r\nAlex"}`, "Players online: 12 / 100"},
		{`{"ok":false,"raw":"Players online: 0 / 7"}`, ""},
		{`{"ok":true,"raw":"Players online: 0 / 7\nPlayers online: 1 / 8"}`, ""},
		{`{"ok":true,"raw":"private: Players online: 0 / 7"}`, ""},
		{`{"ok":true,"raw":"Players online: 1 / 7 Alex"}`, ""},
		{`{"ok":true,"raw":"Players online: 0 / 99999999999999999999999999"}`, ""},
		{`{"ok":true,"raw":"private","Raw":"Players online: 0 / 7"}`, ""},
	} {
		if got := vintageStoryPlayerCount([]byte(tc.body)); got != tc.want {
			t.Errorf("projected %q, want %q for %s", got, tc.want, tc.body)
		}
	}
}

func TestVintageStoryStatsRechecksApprovalAndCountBeforeDisclosure(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx, store, k, reg := newGameRouteFixture(t, map[string]any{
		"game": "vintage-story", "image": "image", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{map[string]any{"id": "server-stats", "command": "stats"}}},
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "stats", "action": "actions.run", "selector": map[string]any{"actionId": "server-stats"}},
		}},
	}, `[{"action":"server.view"},{"action":"players.count"}]`)
	rt := &access.Runtime{Registry: reg, Store: store}
	server, err := rt.Resolve(ctx, "local", ns, "alpha")
	if err != nil || len(server.Candidate.Permissions) != 1 {
		t.Fatalf("resolve command: %v %v", server.Candidate, err)
	}
	c := server.Candidate
	grants, err := json.Marshal([]sa.Grant{{Action: "server.view"}, {Action: "players.count"}, {
		Action: "actions.run", TemplatePermission: &sa.PermissionReference{Template: c.Identity, ID: "stats", Definition: c.Permissions[0].Definition},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE server_access_memberships SET grants=? WHERE user_id=42", string(grants)); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body actionRunReq
		if r.Method != "POST" || r.URL.Path != "/v1/targets/gs-uid/scoped/actions/run" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.ID != "server-stats" || len(body.Params) != 0 ||
			body.Definition != gameaction.Definition([]string{"stats"}, nil) {
			t.Errorf("unexpected agent request %s %s %+v", r.Method, r.URL, body)
		}
		switch calls.Add(1) {
		case 2:
			_, _ = io.WriteString(w, `{"ok":true,"raw":"private"}`)
			return
		case 3:
			if _, err := store.DB.ExecContext(r.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
				VALUES('hold',42,'local','registration',?,'ns','alpha','gs-uid','players.count','[]')`, ns); err != nil {
				t.Error(err)
			}
		}
		_, _ = io.WriteString(w, `{"ok":true,"raw":"private\nPlayers online: 1 / 7\nprivate"}`)
	}))
	defer agent.Close()
	p := &proxy{k: k, transport: testDirectTransport(agent), stdin: panicStdinWriter{t: t}}
	router := chi.NewRouter()
	router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	router.Post("/servers/{name}/actions/run", p.agentAction())
	call := func(payload string, status int, dispatched int32) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "POST", "/servers/alpha/actions/run", strings.NewReader(payload)))
		result := strings.TrimSpace(rec.Body.String())
		if rec.Code != status || calls.Load() != dispatched || strings.Contains(result, "private") ||
			(status == 200 && result != `{"ok":true,"raw":"Players online: 1 / 7"}`) || (status != 200 && strings.Contains(result, "Players online")) {
			t.Fatalf("got %d %s after %d agent calls, want %d after %d", rec.Code, result, calls.Load(), status, dispatched)
		}
	}
	const query = `{"id":"server-stats","definition":"client-supplied"}`
	call(query, 403, 0)
	publishGameCommands(ctx, t, rt, c, access.PublicationChange{Operation: "approve"})
	call(`{"id":"server-stats","params":{"player":"Alex"}}`, 400, 0)
	call(query, 200, 1)
	call(query, 502, 2)
	call(query, 403, 3)
	call(query, 403, 3)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM access_blocks WHERE id='hold'"); err != nil {
		t.Fatal(err)
	}
	call(query, 200, 4)

	// The same query on another image needs a new review.
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(ctx, "tmplx", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl.Object["spec"].(map[string]any)["image"] = "changed"
	if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call(query, 403, 4)
}

func publishGameCommands(ctx context.Context, t *testing.T, rt *access.Runtime, c sa.Candidate, change access.PublicationChange) {
	t.Helper()
	before, err := access.ReadPublication(ctx, rt.Store.DB, c.Identity)
	if err != nil {
		t.Fatal(err)
	}
	after, err := before.Propose(c, change, 1)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := rt.Store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := access.SavePublication(ctx, tx, after); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
