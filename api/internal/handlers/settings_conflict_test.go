package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// A staging server may still be reconciling when a hostname editor saves.
// Retry only on the original UID. Authority changes must still prevent writes.
func TestHostnameEditorDistinguishesConflictFromDenial(t *testing.T) {
	for _, tc := range []struct {
		change string
		want   int
	}{
		{"unchanged", http.StatusOK}, {"heartbeat", http.StatusOK}, {"metadata", http.StatusConflict}, {"status", http.StatusConflict},
		{"mixed", http.StatusForbidden}, {"replacement", http.StatusForbidden}, {"revoked", http.StatusForbidden}, {"session", http.StatusForbidden},
	} {
		t.Run(tc.change, func(t *testing.T) {
			rt, actor, k, gs := inlineTestPlacement(t)
			ctx := auth.WithUser(t.Context(), actor)
			_, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
				VALUES(?,'local','local-generation',?,?,'arena','server-uid','[{"action":"server.view"},{"action":"settings.networking.view","selectors":[{"field":"hostname"}]},{"action":"settings.networking.edit","selectors":[{"field":"hostname"}]}]')`,
				actor.ID, gs.GetNamespace(), "uid-"+gs.GetNamespace())
			if err != nil {
				t.Fatal(err)
			}
			router := chi.NewRouter()
			router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountServerSettings(router, rt.Registry, nil)
			const path = "/servers/arena/settings/networking"
			const hostname = "staging-1797315794866452328.example.test"
			in := sectionData{UID: string(gs.GetUID()), ResourceVersion: gs.GetResourceVersion(), Fields: map[string]any{"hostname": hostname}}
			if tc.change == "mixed" {
				in.Fields["expose"] = "LoadBalancer"
			}
			raw, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPut, path, &ownerRequestReader{reader: strings.NewReader(string(raw)), before: func() {
				switch tc.change {
				case "session":
					if _, err := rt.Store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID); err != nil {
						t.Fatal(err)
					}
				case "revoked":
					if err := blockContentAction(ctx, rt, actor.ID, "settings.networking.edit"); err != nil {
						t.Fatal(err)
					}
				case "metadata", "status", "replacement", "heartbeat":
					gs.SetResourceVersion("38")
					switch tc.change {
					case "heartbeat":
						gs.Object["status"] = map[string]any{"agent": map[string]any{"lastHeartbeat": "2026-01-01T00:00:01Z"}}
					case "metadata":
						gs.SetAnnotations(map[string]string{"gameplane.local/template-baseline": "observed"})
					case "status":
						gs.Object["status"] = map[string]any{"phase": "Ready"}
					case "replacement":
						gs.SetUID("replacement")
					}
					if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("settings %s: %d %s want %d", tc.change, rec.Code, rec.Body, tc.want)
			}
			stored, err := k.GetServer(ctx, gs.GetNamespace(), gs.GetName())
			if err != nil || (strAt(stored, "spec", "networking", "hostname") == hostname) != (tc.want == 200) || strAt(stored, "spec", "networking", "expose") != "" {
				t.Fatalf("unexpected write after %s: %v %v", tc.change, stored, err)
			}
			if tc.change == "heartbeat" && (stored.GetResourceVersion() != "38" || strAt(stored, "status", "agent", "lastHeartbeat") != "2026-01-01T00:00:01Z") {
				t.Fatal("scoped edit discarded the agent observation")
			}
			if tc.want != http.StatusConflict {
				return
			}
			in.ResourceVersion = "38"
			rr := doWithUserContext(ctx, t, router, http.MethodPut, path, in, actor)
			if rr.Code != http.StatusOK {
				t.Fatalf("retry %d %s", rr.Code, rr.Body)
			}
		})
	}
}
