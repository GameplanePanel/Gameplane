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
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestPlayerListRechecksViewsDetailsAndReferencesBeforeReturningRows(t *testing.T) {
	const rawID = "76561197960287930"
	const entry = `[{"name":"76561197960287930","steamId":"76561197960287930","faction":"private-team","reason":"private-reason","source":"private-source"}]`
	for _, tc := range []struct{ path, view, extra, target, body string }{
		{"/players/banned", "players.bans", `,{"action":"players.banDetails"},{"action":"players.unban"}`, "players.unban", entry},
		{"/players/operators", "players.operators", "", "", entry},
		{"/players/whitelist", "allowlist.view", `,{"action":"allowlist.remove"}`, "allowlist.remove", `["76561197960287930"]`},
	} {
		t.Run(tc.view, func(t *testing.T) {
			base := `[{"action":"server.view"},{"action":"` + tc.view + `"}`
			full := base + `,{"action":"players.identityDetails"}` + tc.extra + "]"
			ctx, store, k, reg := newGameRouteFixture(t, map[string]any{
				"game": "minecraft-java", "image": "image", "rcon": map[string]any{"protocol": "source"},
				"capabilities": map[string]any{"players": map[string]any{
					"banList": map[string]any{"command": "banlist"}, "unban": "pardon {{.Player}}",
					"whitelist": map[string]any{"list": "whitelist list", "remove": "whitelist remove {{.Player}}"},
				}},
			}, full)
			var calls atomic.Int32
			agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/targets/gs-uid"+tc.path {
					t.Errorf("unbound player request: %s", r.URL)
				}
				change := func(requestCtx context.Context, grants string) {
					if _, err := store.DB.ExecContext(requestCtx, "UPDATE server_access_memberships SET grants=? WHERE user_id=42", grants); err != nil {
						t.Error(err)
					}
				}
				switch calls.Add(1) {
				case 2:
					change(r.Context(), base+"]")
				case 3:
					change(r.Context(), full)
				case 4:
					change(r.Context(), `[{"action":"server.view"}]`)
				case 5:
					if _, err := store.DB.ExecContext(r.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=42"); err != nil {
						t.Error(err)
					}
				case 6:
					obj, err := k.GetServer(r.Context(), scope.DefaultNamespace, "alpha")
					if err != nil {
						t.Error(err)
						return
					}
					obj.SetUID("replacement")
					if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Update(r.Context(), obj, metav1.UpdateOptions{}); err != nil {
						t.Error(err)
					}
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer agent.Close()
			p := &proxy{k: k, transport: testDirectTransport(agent)}
			sessions := auth.NewSessionStore(store)
			sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
			router := chi.NewRouter()
			router.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
			router.Get("/servers/{name}"+tc.path, p.gameHTTP(tc.path))
			call := func() *httptest.ResponseRecorder {
				t.Helper()
				token, _, err := sessions.Create(t.Context(), 42)
				if err != nil {
					t.Fatal(err)
				}
				rec := httptest.NewRecorder()
				path := "/servers/alpha" + tc.path
				if tc.view == "allowlist.view" {
					path += "?projection=entries"
				}
				req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
				req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
				router.ServeHTTP(rec, req)
				return rec
			}
			rec := call()
			var rows []rosterEntry
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &rows) != nil || len(rows) != 1 ||
				rows[0].DisplayName != rawID || tc.target != "" && rows[0].Targets[tc.target] == "" ||
				(tc.view == "players.bans") != (rows[0].Reason == "private-reason" && rows[0].Source == "private-source") {
				t.Fatalf("unexpected permitted list: %d %s", rec.Code, rec.Body)
			}
			for _, change := range []string{"revoked details", "late grant"} {
				rec = call()
				if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `[{"displayName":"Player","name":"Player"}]` {
					t.Fatalf("%s: %d %s", change, rec.Code, rec.Body)
				}
			}
			for _, change := range []string{"list revoked", "session revoked", "UID replaced"} {
				if change == "session revoked" {
					if _, err := store.DB.ExecContext(ctx, "UPDATE server_access_memberships SET grants=? WHERE user_id=42", full); err != nil {
						t.Fatal(err)
					}
				}
				rec = call()
				if rec.Code != 403 || strings.TrimSpace(rec.Body.String()) != "operation unavailable" {
					t.Fatalf("%s: %d %s", change, rec.Code, rec.Body)
				}
			}
			if calls.Load() != 6 {
				t.Fatalf("expected all six calls to reach the game, got %d", calls.Load())
			}
		})
	}
}
