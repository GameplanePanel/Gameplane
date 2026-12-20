package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func checkBoundStream(t *testing.T, rt *access.Runtime, userID int64, method, path string, validate func(context.Context, int64) bool, handle func(context.Context)) {
	t.Helper()
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	token, csrf, err := sessions.Create(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	request.Header.Set("X-Gameplane-CSRF", csrf)
	request.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
	interval := time.Hour
	if validate == nil {
		validate = rbac.StreamGrantValidator(rt.Registry)
	} else {
		interval = 250 * time.Millisecond
	}
	stream := sessions.RevalidateStreams(func(*http.Request) bool { return true }, interval, validate)
	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handle(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	response := httptest.NewRecorder()
	sessions.Authenticate(rbac.MiddlewareWithServerAccess(rt, nil)(stream(route))).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("stream admission returned %d %s", response.Code, response.Body)
	}
}

func TestLogStreamUsesOnlyCurrentTargetAndCredential(t *testing.T) {
	for _, revoke := range []string{"logs.live", "server.view", "namespace", "owner", "template", "session"} {
		t.Run(revoke, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t, "servers:read")
			seedRole(t, rt.Store, "promotion", "servers:read", "servers:write")
			seedRole(t, rt.Store, "elsewhere", "servers:read")
			if _, err := rt.Store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
				VALUES(?, 'elsewhere', 'remote', ?, 'workload', 'remote-generation', ?)`, user.ID, gs.GetNamespace(), "uid-"+gs.GetNamespace()); err != nil {
				t.Fatal(err)
			}
			typed := k.Typed.(*kubefake.Clientset)
			dynamic := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			grant := rbac.StreamGrantValidator(rt.Registry)
			var armed atomic.Bool
			checked := make(chan bool, 1)
			tick := func(ctx context.Context, id int64) bool {
				observe := armed.Swap(false)
				start := len(typed.Actions())
				valid := grant(ctx, id)
				if observe {
					checked <- valid && auth.StreamTick(ctx) && len(typed.Actions())-start == 2
				}
				return valid
			}
			checkBoundStream(t, rt, user.ID, http.MethodGet, "/ws/servers/arena/logs", tick, func(ctx context.Context) {
				caller := auth.UserFromContext(ctx)
				if !caller.Can("servers:read", true, "remote", gs.GetNamespace()) {
					t.Fatal("unrelated scope missing at admission")
				}
				// Lose the remote cluster and change the primary role, retaining
				// both the local log and replay grants.
				if err := k.Clusters().Delete(ctx, "remote", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
				pgBindContext(ctx, t, rt.Store, user.ID, "promotion")
				if !auth.RevalidateStreamSession(ctx) || !grant(ctx, user.ID) {
					t.Fatal("unrelated role or cluster change prevented handoff")
				}
				dynamic.ClearActions()
				armed.Store(true)
				select {
				case valid := <-checked:
					if !valid {
						t.Fatal("expected one fresh namespace and registration pair")
					}
				case <-ctx.Done():
					t.Fatal("unrelated change closed a live local stream")
				case <-time.After(5 * time.Second):
					t.Fatal("no periodic policy check")
				}
				for _, a := range dynamic.Actions() {
					if a.GetResource().Resource == "clusters" {
						t.Fatal("unrelated registration probed by a local stream")
					}
				}
				switch revoke {
				case "logs.live", "server.view":
					if err := blockContentAction(ctx, rt, user.ID, revoke); err != nil {
						t.Fatal(err)
					}
				case "namespace":
					if err := k.Typed.CoreV1().Namespaces().Delete(ctx, gs.GetNamespace(), metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
				case "owner":
					gs.SetAnnotations(map[string]string{"gameplane.local/owner-id": "42"})
					if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "template":
					templates := k.Dynamic.Resource(kube.GVRs["templates"])
					tmpl, err := templates.Get(ctx, "game", metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					tmpl.SetUID("replacement")
					if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "session":
					if err := auth.NewSessionStore(rt.Store).DeleteForUser(ctx, user.ID); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
					t.Fatal("stream survived revocation or target replacement")
				}
			})
		})
	}
}

func TestCaptureDownloadRechecksOnlyBoundBackend(t *testing.T) {
	for _, remove := range []string{"captures:server:read", "captures:server:download"} {
		t.Run(remove, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t, "captures:server:read", "captures:server:download", "captures:node:read", "captures:node:download")
			captures := k.Dynamic.Resource(kube.GVRNetworkCapture).Namespace(scope.DefaultNamespace)
			nc := newCompletedNetworkCapture(t, "capture", gs.GetName(), time.Minute, 3600)
			nc.SetUID("pinned")
			nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: "server"})
			nc.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: gs.GetAPIVersion(), Kind: gs.GetKind(), Name: gs.GetName(), UID: gs.GetUID()}})
			if _, err := captures.Create(t.Context(), nc, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			checkBoundStream(t, rt, user.ID, http.MethodGet, "/servers/arena:capture-file?id=capture", nil, func(ctx context.Context) {
				valid := rbac.StreamGrantValidator(rt.Registry)
				if !valid(ctx, user.ID) {
					t.Fatal("authorized server capture rejected")
				}
				for _, backend := range []string{"node", "server"} {
					nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: backend})
					if _, err := captures.Update(ctx, nc, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
					if valid(ctx, user.ID) != (backend == "server") {
						t.Fatalf("did not pin original backend across change to %s", backend)
					}
				}
				for _, key := range []string{"captures:node:download", remove} {
					if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", key); err != nil {
						t.Fatal(err)
					}
					if !auth.RevalidateStreamSession(ctx) || valid(ctx, user.ID) != (key != remove) {
						t.Fatalf("incorrect server capture access after revoking %s", key)
					}
				}
			})
		})
	}
}

func TestAuditExportRechecksOnlyAuditRead(t *testing.T) {
	rt, u, _, _ := inlineTestPlacement(t, "audit:read", "servers:read")
	checkBoundStream(t, rt, u.ID, http.MethodGet, "/admin/audit/export", nil, func(ctx context.Context) {
		for _, key := range []string{"servers:read", "audit:read"} {
			if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", key); err != nil {
				t.Fatal(err)
			}
			if auth.RevalidateStreamSession(ctx) != (key != "audit:read") {
				t.Fatalf("incorrect export authority after revoking %s", key)
			}
		}
	})
}

func TestContentUploadCannotFollowANewModDirectory(t *testing.T) {
	rt, user, k, _ := contentTestPlacement(t)
	checkBoundStream(t, rt, user.ID, http.MethodPost, "/servers/arena/mods/upload", nil, func(ctx context.Context) {
		valid := rbac.StreamGrantValidator(rt.Registry)
		if !valid(ctx, user.ID) {
			t.Fatal("authorized upload rejected")
		}
		templates := k.Dynamic.Resource(kube.GVRs["templates"])
		tmpl, err := templates.Get(ctx, "game", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := unstructured.SetNestedField(tmpl.Object, "changed", "spec", "capabilities", "mods", "path"); err != nil {
			t.Fatal(err)
		}
		if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if valid(ctx, user.ID) {
			t.Fatal("a different mod directory inherited the open upload")
		}
	})
}
