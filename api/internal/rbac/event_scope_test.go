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
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestEventStreamPinsWorkloadThroughIdleTicks(t *testing.T) {
	store := migratedStore(t)
	if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO users(id,username,display_name,email) VALUES (81,'reader','','')"); err != nil {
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
				if err != nil || !EventScopeMatches(ctx, id) || !StreamGrantValidator(reg)(ctx, 81) {
					t.Fatal("initial event scope refused", err)
				}
				wrong := id
				wrong.NamespaceUID = "other"
				if EventScopeMatches(ctx, wrong) {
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
					if EventScopeMatches(ctx, id) {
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
	if !EventScopeMatches(t.Context(), scope.WorkloadIdentity{}) {
		t.Fatal("unbound fixture changed")
	}
}
