package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestEventStreamAuthorizationAtHandoff(t *testing.T) {
	for _, mode := range []string{"valid", "wrong frame", "session", "role", "client", "registration", "namespace"} {
		t.Run(mode, func(t *testing.T) {
			store, reg := newTestStore(t), bindingTestRegistry()
			seedRole(t, store, "catalog-reader", "templates:read")
			id := seedUser(t, store, "subscriber", "catalog-reader", "")
			pgBind(t, store, id, "catalog-reader")
			sessions := auth.NewSessionStore(store)
			token, _, err := sessions.Create(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			local, _ := reg.Get("local")
			k := fleetTestClient()
			k.Typed = local.Typed
			reg.Set("local", k)
			rt := &access.Runtime{Registry: reg, Store: store}
			tmpl := fleetObject("GameTemplate", "", "catalog", "template-uid")
			tmpl.SetResourceVersion("1")
			tmpl.SetAnnotations(map[string]string{lastAppliedManifest: "private-manifest"})
			tmpl.Object["spec"] = map[string]any{"configSchema": []any{map[string]any{"name": "API_PASSWORD", "type": "password", "default": "private-value"}}}
			fw := watch.NewFakeWithChanSize(10, false)
			fw.Add(tmpl)
			if mode == "wrong frame" {
				wrong := tmpl.DeepCopy()
				wrong.SetKind("GameServer")
				fw.Add(wrong)
				wrong = tmpl.DeepCopy()
				wrong.SetNamespace(scope.DefaultNamespace)
				fw.Modify(wrong)
				wrong = tmpl.DeepCopy()
				wrong.SetAPIVersion("other/v1")
				fw.Delete(wrong)
				wrong = tmpl.DeepCopy()
				wrong.SetUID("")
				fw.Add(wrong)
				wrong = tmpl.DeepCopy()
				wrong.SetResourceVersion("")
				fw.Modify(wrong)
				fw.Error(tmpl)
			} else {
				next := tmpl.DeepCopy()
				next.SetResourceVersion("2")
				fw.Modify(next)
			}
			fw.Stop()
			opened := false
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a clienttesting.Action) (bool, watch.Interface, error) {
				if a.GetResource() != kube.GVRs["templates"] {
					return true, watch.NewEmptyWatch(), nil
				}
				opened = true
				if mode == "session" {
					if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM sessions WHERE user_id=?", id); err != nil {
						t.Fatal(err)
					}
				}
				return true, fw, nil
			})
			w := &deleteOnFlush{ResponseRecorder: httptest.NewRecorder(), afterFirst: func() {
				switch mode {
				case "role":
					if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='catalog-reader'"); err != nil {
						t.Fatal(err)
					}
				case "client":
					next := fleetTestClient()
					next.Typed = k.Typed
					reg.Set("local", next)
				case "registration", "namespace":
					name := scope.DefaultNamespace
					if mode == "registration" {
						name = metav1.NamespaceSystem
					}
					ri := k.Typed.CoreV1().Namespaces()
					obj, err := ri.Get(t.Context(), name, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					obj.UID = "replacement"
					if _, err := ri.Update(t.Context(), obj, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}}
			ctx := access.WithRuntime(t.Context(), rt)
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil)
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			stream := sessions.RevalidateStreams(func(*http.Request) bool { return true }, time.Hour, rbac.StreamGrantValidator(reg))
			sessions.Authenticate(stream(eventsHandler(reg))).ServeHTTP(w, req)
			want := 1
			switch mode {
			case "valid":
				want = 2
			case "session":
				want = 0
			}
			body := w.Body.String()
			if strings.Contains(body, "private-") || want > 0 && !strings.Contains(body, configRedactedMarker) {
				t.Fatalf("watch failed to preserve redaction: %s", body)
			}
			if !opened || strings.Count(body, "data: ") != want || want > 0 && !strings.Contains(body, `"eventType":"ADDED"`) {
				t.Fatalf("watch opened %t, want %d frames, got HTTP %d %s", opened, want, w.Code, body)
			}
		})
	}
}
