package rbac

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestEventStreamPinsWorkloadThroughIdleTicks(t *testing.T) {
	store := migratedStore(t)
	if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO users(id,username,display_name,email,role) VALUES (81,'reader','','','viewer')"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(t.Context(), nil, 81, scope.DefaultCluster, RoleViewer); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	token, _, err := sessions.Create(t.Context(), 81)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"registration", "namespace", "client", "removed"} {
		t.Run(change, func(t *testing.T) {
			reg := kube.NewRegistry(scope.DefaultCluster)
			client := &kube.Client{
				Typed: kubefake.NewClientset(
					&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
					&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "namespace"}},
				),
				Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
			}
			reg.Set(scope.DefaultCluster, client)
			rt := &access.Runtime{Registry: reg, Store: store}
			stream := sessions.RevalidateStreams(func(*http.Request) bool { return true }, 100*time.Millisecond, StreamGrantValidator(reg))
			handler := sessions.Authenticate(MiddlewareWithServerAccess(rt, nil)(stream(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := req.Context()
				id, err := reg.ResolveWorkloadScope(ctx, scope.DefaultCluster, scope.DefaultNamespace)
				if err != nil || !EventScopeMatches(ctx, id, client) || !StreamGrantValidator(reg)(ctx, 81) {
					t.Fatal("initial event scope refused", err)
				}
				other := auth.WithUser(ctx, &auth.User{ID: 82})
				if EventScopeMatches(other, id, client) || EventScopeMatches(access.WithRuntime(ctx, &access.Runtime{Registry: reg, Store: store}), id, client) {
					t.Fatal("event scope accepted a substituted caller or runtime")
				}
				wrong := id
				wrong.NamespaceUID = "other"
				if EventScopeMatches(ctx, wrong, client) {
					t.Fatal("event stream accepted wrong scope")
				}
				switch change {
				case "registration", "namespace":
					name := scope.DefaultNamespace
					if change == "registration" {
						name = metav1.NamespaceSystem
					}
					namespaces := client.Typed.CoreV1().Namespaces()
					live, err := namespaces.Get(ctx, name, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					live.UID = "replacement"
					if _, err := namespaces.Update(ctx, live, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "client":
					reg.Set(scope.DefaultCluster, &kube.Client{Typed: client.Typed, Dynamic: client.Dynamic})
					if EventScopeMatches(ctx, id, client) {
						t.Fatal("registration client changed without closing stream")
					}
				case "removed":
					reg.Remove(scope.DefaultCluster)
				}
				select {
				case <-ctx.Done():
					w.WriteHeader(http.StatusNoContent)
				case <-time.After(3 * time.Second):
					t.Fatal("idle event stream remained open after target change")
				}
			}))))
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/events", nil)
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			reply := httptest.NewRecorder()
			handler.ServeHTTP(reply, req)
			if reply.Code != http.StatusNoContent {
				t.Fatalf("idle stream %d %s", reply.Code, reply.Body)
			}
		})
	}
	if EventScopeMatches(t.Context(), scope.WorkloadIdentity{}, nil) {
		t.Fatal("accepted a stream without RBAC admission")
	}
}

func TestEventStreamNeedsAReadableCollectionOrLiveServer(t *testing.T) {
	ctx, store := t.Context(), migratedStore(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES('subscriber')")
	exec("INSERT INTO users(id,username,role) VALUES(91,'reader','subscriber')")
	if err := store.SetClusterRoleBinding(ctx, nil, 91, scope.DefaultCluster, "subscriber"); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	token, _, err := sessions.Create(ctx, 91)
	if err != nil {
		t.Fatal(err)
	}
	ns := scope.DefaultNamespace
	reg := kube.NewRegistry(scope.DefaultCluster)
	client := &kube.Client{
		Typed: kubefake.NewClientset(
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "namespace"}},
		),
		Dynamic: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{kube.GVRs["servers"]: "GameServerList"}),
	}
	reg.Set(scope.DefaultCluster, client)
	rt := &access.Runtime{Registry: reg, Store: store}
	var check func(*http.Request)
	handler := sessions.Authenticate(MiddlewareWithServerAccess(rt, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	call := func(suffix string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "/events"+suffix, nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("events%s got %d %s, want %d", suffix, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	missing := call("?cluster=unknown", http.StatusBadRequest)
	hidden := func() {
		t.Helper()
		if got := call("", http.StatusBadRequest); got != missing {
			t.Fatalf("hidden and missing scopes differed: %q, %q", got, missing)
		}
	}
	hidden()
	for _, key := range []string{"servers:inventory", "servers:create", "backups:read", "schedules:read", "servers:read", "templates:read"} {
		exec("INSERT INTO role_permissions(role_name, permission) VALUES('subscriber',?)", key)
		if key == "servers:read" || key == "templates:read" {
			call("", http.StatusNoContent)
		} else {
			hidden()
		}
		exec("DELETE FROM role_permissions WHERE role_name='subscriber'")
	}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer"}}
	obj.SetNamespace(ns)
	obj.SetName("arena")
	obj.SetUID("arena-uid")
	obj.SetAnnotations(map[string]string{"gameplane.local/collaborators": "91"})
	if _, err := client.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	hidden()
	exec("INSERT INTO role_permissions(role_name, permission) VALUES('subscriber','servers:inventory')")
	hidden()
	exec("INSERT INTO role_permissions(role_name, permission) VALUES('subscriber','backups:read')")
	call("", http.StatusNoContent)
	exec("DELETE FROM role_permissions WHERE role_name='subscriber'")
	exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(91,'local',?,'arena','registration','namespace','arena-uid','[{"action":"server.view"}]')`, ns)
	check = func(req *http.Request) {
		valid := StreamGrantValidator(reg)
		if !valid(req.Context(), 91) || valid(req.Context(), 92) {
			t.Fatal("event stream used the wrong subject")
		}
		exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES('view',91,'local','registration',?,'namespace','arena','arena-uid','server.view','[]')`, ns)
		if valid(req.Context(), 91) {
			t.Fatal("idle event stream lost its last server view but stayed open")
		}
	}
	call("", http.StatusNoContent)
	check = nil
	hidden()
}
