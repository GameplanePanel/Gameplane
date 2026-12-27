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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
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
	for _, mode := range []string{"admin", "catalog", "selected", "selected-discoverable", "wrong-uid", "no-provision", "changed", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			grants := []string{"servers:create", "templates:use"}
			if mode == "selected-discoverable" {
				grants = append(grants, "servers:read")
			}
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
			visible := full || mode == "selected" || mode == "selected-discoverable"
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &rows) != nil || (len(rows.Items) == 1) != visible || strings.Contains(rr.Body.String(), "sensitive-key") || strings.Contains(rr.Body.String(), "private-image") != full {
				t.Fatalf("%d %s", rr.Code, rr.Body)
			}
			if visible && (rows.Items[0].TemplatesLimited == full || len(rows.Items[0].Templates) != 1 || len(rows.Items[0].SecurityFields) != 0) {
				t.Fatal(rr.Body)
			}
			if visible {
				for _, target := range []string{"/templates", "/templates/game"} {
					catalog := tokenProjection(t.Context(), r, bearer, "GET", target)
					want := http.StatusForbidden
					if full {
						want = http.StatusOK
					} else if mode == "selected" {
						// A creation input grant alone cannot discover clusters
						// through the raw MCP catalog (spec 037, FR-021).
						unknown := tokenProjection(t.Context(), r, bearer, "GET", target+"?cluster=missing")
						want = http.StatusBadRequest
						if unknown.Code != want || catalog.Body.String() != unknown.Body.String() {
							t.Fatalf("%s exposed a hidden registration: %d %s vs %d %s", target, catalog.Code, catalog.Body, unknown.Code, unknown.Body)
						}
					}
					if catalog.Code != want || strings.Contains(catalog.Body.String(), "private-image") != full || strings.Contains(catalog.Body.String(), "sensitive-key") {
						t.Fatalf("%s: %d %s", target, catalog.Code, catalog.Body)
					}
				}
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
		Image       bool            `json:"canOverrideImage"`
		Capture     captureControls `json:"capture"`
		Permissions []string        `json:"permissions"`
	}
	if json.Unmarshal([]byte(raw), &info) != nil || !info.Capture.Read || info.Capture.EditRetention || info.Capture.Enable || info.Capture.Disable || info.Capture.Start || info.CanWrite || info.CanDelete || info.CanControl || info.Full || info.Image || slices.Contains(info.Permissions, "servers:write") {
		t.Fatal(raw)
	}
	if rr := tokenProjection(t.Context(), r, token, "POST", "/servers/arena:capture-start"); rr.Code != 403 {
		t.Fatalf("write %d %s", rr.Code, rr.Body)
	}
	seedTokenCaptures(t, k, gs)
	checkCaptureMetadata(t, get("/servers/arena:captures"), "server-sample", "node-sample")
	if rr := tokenProjection(t.Context(), r, token, "GET", "/servers/arena:capture-file?id=server-sample"); rr.Code != 403 {
		t.Fatalf("raw file %d %s", rr.Code, rr.Body)
	}
}

func seedTokenCaptures(t *testing.T, k *kube.Client, gs *unstructured.Unstructured) {
	t.Helper()
	objects := []runtime.Object{gs}
	for _, backend := range []string{"server", "node"} {
		nc := newCaptureNetworkCapture(backend+"-sample", gs.GetName(), "Running")
		nc.SetUID(types.UID(backend + "-capture"))
		nc.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: gs.GetAPIVersion(), Kind: "GameServer", Name: gs.GetName(), UID: gs.GetUID()}})
		nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: backend})
		if err := unstructured.SetNestedField(nc.Object, "host 192.0.2.14", "spec", "filter"); err != nil {
			t.Fatal(err)
		}
		objects = append(objects, nc)
	}
	k.Dynamic = fleetTestClient(objects...).Dynamic
}

func checkCaptureMetadata(t *testing.T, body string, expected ...string) {
	t.Helper()
	var result captureListResp
	if json.Unmarshal([]byte(body), &result) != nil || len(result.Captures) != len(expected) || result.Total != len(expected) || strings.Contains(body, "192.0.2.14") {
		t.Fatalf("unexpected metadata %s", body)
	}
	ids := make([]string, 0, len(result.Captures))
	for _, row := range result.Captures {
		if row.Filter != configRedactedMarker ||
			row.Controls == nil || *row.Controls != (captureItemControls{}) {
			t.Fatalf("unexpected capture projection %#v", row)
		}
		ids = append(ids, row.CaptureID)
	}
	slices.Sort(ids)
	slices.Sort(expected)
	if !slices.Equal(ids, expected) {
		t.Fatalf("capture ids = %v, want %v", ids, expected)
	}
}

func TestMCPRechecksOnlyGrantedCaptureMetadata(t *testing.T) {
	for _, tc := range []struct {
		grant string
		rows  []string
	}{
		{"captures:server:read", []string{"server-sample"}},
		{"captures:node:read", []string{"node-sample"}},
		{"captures:manage", []string{"server-sample", "node-sample"}},
	} {
		t.Run(tc.grant, func(t *testing.T) {
			ctx := t.Context()
			rt, u, k, gs := inlineTestPlacement(t, tc.grant)
			seedTokenCaptures(t, k, gs)
			r, _, _, token := readOnlyCaller(t, rt, u.ID)
			list := func() *httptest.ResponseRecorder {
				return tokenProjection(ctx, r, token, "GET", "/servers/arena:captures")
			}
			rr := list()
			if rr.Code != http.StatusOK {
				t.Fatalf("read %d %s", rr.Code, rr.Body)
			}
			checkCaptureMetadata(t, rr.Body.String(), tc.rows...)
			revoked := false
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "networkcaptures", func(clienttesting.Action) (bool, runtime.Object, error) {
				if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", tc.grant); err != nil {
					t.Fatal(err)
				}
				revoked = true
				return false, nil, nil
			})
			if rr := list(); !revoked || rr.Code != http.StatusForbidden || strings.Contains(rr.Body.String(), "-sample") {
				t.Fatalf("revoked=%v status=%d %s", revoked, rr.Code, rr.Body)
			}
		})
	}
}
