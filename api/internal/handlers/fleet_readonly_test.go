package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func readOnlyCaller(t *testing.T, rt *access.Runtime, id int64) (chi.Router, *auth.SessionStore, auth.MCPToken, string) {
	t.Helper()
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	token, bearer, err := sessions.CreateMCPToken(t.Context(), id, "read projections", 7)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, sessions.MCPTokenGuard, rbac.MiddlewareWithServerAccess(rt, nil))
	MountFleet(r, rt.Registry, rt.Store)
	MountOwnership(r, rt.Registry, rt.Store)
	MountResources(r, rt.Registry, rt.Store)
	MountCluster(r, rt.Registry, rt.Store, "", false, "")
	MountModules(r, rt.Registry.Default(), "gameplane")
	MountCapture(r, rt.Registry, audit.New(rt.Store), captureTestCfg, "", "", "")
	return r, sessions, token, bearer
}

func tokenProjection(ctx context.Context, r http.Handler, bearer, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, path, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr
}

func TestMCPPlacementReadUsesCurrentActorAndSelectedTemplate(t *testing.T) {
	for _, mode := range []string{"admin", "catalog", "selected", "wrong-uid", "no-provision", "changed", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			grants := []string{"servers:create", "templates:use"}
			if mode == "catalog" {
				grants = []string{"servers:write", "templates:read"}
			}
			if mode == "no-provision" {
				grants = []string{"templates:read"}
			}
			rt, u, k, _ := inlineTestPlacement(t, grants...)
			actor := u.ID
			if mode == "admin" {
				actor = bindingTestAdmin(t, rt.Store)
			}
			if slices.Contains(grants, "templates:use") {
				uid := "template-uid"
				if mode == "wrong-uid" {
					uid = "old-template-uid"
				}
				if _, err := rt.Store.DB.ExecContext(t.Context(), "INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES ('inline-manager','templates:use',?)", uid); err != nil {
					t.Fatal(err)
				}
			}
			template := fleetObject("GameTemplate", "", "game", "template-uid")
			template.Object["spec"] = map[string]any{"image": "private-image", "configSchema": []any{map[string]any{"name": "TOKEN", "type": "password", "default": "sensitive-key"}}}
			if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), template, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			r, sessions, token, bearer := readOnlyCaller(t, rt, actor)
			if mode == "changed" || mode == "revoked" {
				k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gametemplates", func(clienttesting.Action) (bool, runtime.Object, error) {
					if mode == "changed" {
						if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='servers:create'"); err != nil {
							t.Error(err)
						}
					} else if err := sessions.RevokeMCPToken(t.Context(), actor, token.ID); err != nil {
						t.Error(err)
					}
					return false, nil, nil
				})
			}
			rr := tokenProjection(t.Context(), r, bearer, "GET", "/fleet/placements?cluster=local&namespace="+scope.DefaultNamespace)
			var rows fleetResult[fleetPlacement]
			full := mode == "admin" || mode == "catalog"
			visible := full || mode == "selected"
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &rows) != nil || (len(rows.Items) == 1) != visible || strings.Contains(rr.Body.String(), "sensitive-key") || strings.Contains(rr.Body.String(), "private-image") != full {
				t.Fatalf("%d %s", rr.Code, rr.Body)
			}
			if visible && (rows.Items[0].TemplatesLimited == full || len(rows.Items[0].Templates) != 1 || len(rows.Items[0].SecurityFields) != 0) {
				t.Fatal(rr.Body)
			}
		})
	}
}

func TestMCPAdministratorKeepsReadsWithoutMutationHints(t *testing.T) {
	rt, _, k, gs := inlineTestPlacement(t)
	r, _, _, token := readOnlyCaller(t, rt, bindingTestAdmin(t, rt.Store))
	get := func(path string) string {
		t.Helper()
		rr := tokenProjection(t.Context(), r, token, "GET", path)
		if rr.Code != 200 {
			t.Fatalf("%s %d %s", path, rr.Code, rr.Body)
		}
		return rr.Body.String()
	}
	for _, path := range []string{"/servers", "/users/me/servers"} {
		if body := get(path); !strings.Contains(body, "server-uid") {
			t.Fatal(body)
		}
	}
	if body := get("/modules/sources"); !strings.Contains(body, `"canLinkCredential":false`) {
		t.Fatal(body)
	}
	if body := get("/cluster"); !strings.Contains(body, `"nodes"`) {
		t.Fatal(body)
	}
	raw := get("/servers/arena/access")
	var info struct {
		fleetServerAccess
		Full        bool            `json:"fullSettings"`
		Capture     captureControls `json:"capture"`
		Permissions []string        `json:"permissions"`
	}
	if json.Unmarshal([]byte(raw), &info) != nil || !info.Capture.Read || info.Capture.EditRetention || info.Capture.Enable || info.Capture.Disable || info.Capture.Start || info.CanWrite || info.CanDelete || info.CanControl || info.Full || slices.Contains(info.Permissions, "servers:write") {
		t.Fatal(raw)
	}
	if rr := tokenProjection(t.Context(), r, token, "POST", "/servers/arena:capture-start"); rr.Code != 403 {
		t.Fatalf("write %d %s", rr.Code, rr.Body)
	}
	nc := newCaptureNetworkCapture("sample", "arena", "Running")
	nc.SetUID("capture-uid")
	nc.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: gs.GetAPIVersion(), Kind: "GameServer", Name: "arena", UID: gs.GetUID()}})
	nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: "server"})
	k.Dynamic = fleetTestClient(gs, nc).Dynamic
	if body := get("/servers/arena:captures"); !strings.Contains(body, "sample") || !strings.Contains(body, `"stop":false`) || strings.Contains(body, `"download":true`) || strings.Contains(body, `"delete":true`) {
		t.Fatal(body)
	}
}
