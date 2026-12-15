package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func mountedRootSettings(rt *access.Runtime) chi.Router {
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountSecuritySettings(r, rt.Registry, audit.New(rt.Store))
	return r
}

func installRootSwitch(t *testing.T, k *kube.Client, value string) *kubefake.Clientset {
	t.Helper()
	cs := k.Typed.(*kubefake.Clientset)
	if _, err := cs.CoreV1().ConfigMaps(secSetNamespace).Create(t.Context(), secSetConfigMap(value), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	cs.ClearActions()
	return cs
}

func TestRootPolicyChecksAtDispatch(t *testing.T) {
	for _, mode := range []string{"enable", "broad", "read-revoked", "action-revoked", "read-only", "audit", "client", "namespace", "registration"} {
		t.Run(mode, func(t *testing.T) {
			grants := []string{"security:rootOverrides:read", "security:rootOverrides:enable"}
			if mode == "broad" {
				grants = []string{"config:read", "config:manage"}
			}
			rt, actor, home, _ := inlineTestPlacement(t, grants...)
			rt.Registry.SetControlPlaneNamespace(secSetNamespace)
			cs := installRootSwitch(t, home, "false")
			ctx := auth.WithUser(t.Context(), actor)
			revoke := func(key string) {
				t.Helper()
				if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", key); err != nil {
					t.Fatal(err)
				}
			}
			method := http.MethodPut
			before := func() {}
			want := http.StatusForbidden
			switch mode {
			case "enable", "broad":
				want = http.StatusOK
			case "read-revoked", "read-only":
				method = http.MethodGet
				if mode == "read-only" {
					want = http.StatusOK
				}
				cs.PrependReactor("get", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) {
					if mode == "read-only" {
						revoke(grants[1])
					} else {
						revoke(grants[0])
					}
					return false, nil, nil
				})
			case "action-revoked":
				before = func() { revoke(grants[1]) }
			case "audit":
				_, err := rt.Store.DB.ExecContext(ctx, `CREATE TRIGGER withdraw_root AFTER INSERT ON audit_events
					WHEN NEW.reason LIKE 'allowRootOverrides:%'
					BEGIN DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='security:rootOverrides:enable'; END`)
				if err != nil {
					t.Fatal(err)
				}
			case "client":
				before = func() { rt.Registry.Set("local", &kube.Client{Typed: cs, Dynamic: home.Dynamic}) }
			case "namespace":
				before = func() { rt.Registry.SetControlPlaneNamespace("different") }
			case "registration":
				before = func() {
					ns := cs.CoreV1().Namespaces()
					sys, err := ns.Get(ctx, metav1.NamespaceSystem, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					sys.UID = "new-registration"
					if _, err := ns.Update(ctx, sys, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			req := httptest.NewRequestWithContext(ctx, method, "/security-settings", &ownerRequestReader{reader: strings.NewReader(`{"allowRootOverrides":true}`), before: before})
			rec := httptest.NewRecorder()
			mountedRootSettings(rt).ServeHTTP(rec, req)
			stored := method == http.MethodPut && want == 200
			if rec.Code != want || secSetWrites(cs) != stored || (secSetStoredValue(t, cs) == "true") != stored {
				t.Fatalf("root response %d %s writes=%t", rec.Code, rec.Body, secSetWrites(cs))
			}
			if mode == "read-only" && !strings.Contains(rec.Body.String(), `"canEnable":false`) {
				t.Fatal(rec.Body)
			}
			if mode == "audit" {
				var failed int
				err := rt.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_events WHERE reason='security_save_failed' AND status=403").Scan(&failed)
				if err != nil || failed != 1 {
					t.Fatalf("refused save audit rows=%d err=%v", failed, err)
				}
			}
		})
	}
}

func TestRootPolicyScopeAndConfigMapIdentity(t *testing.T) {
	for _, mode := range []string{"remote", "wrong-name", "wrong-namespace", "malformed", "deleting", "missing-uid", "missing-version", "changed-namespace", "wrong-registration"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			rt, actor, home, _ := inlineTestPlacement(t)
			bindAccountActor(t, rt.Store, actor, "admin")
			rt.Registry.SetControlPlaneNamespace(secSetNamespace)
			local := installRootSwitch(t, home, "false")
			remote, _ := rt.Registry.Get("remote")
			cs := installRootSwitch(t, remote, "false")
			row := newCluster("remote", map[string]any{"controlPlaneNamespace": secSetNamespace}, nil)
			row.SetUID("remote-generation")
			switch mode {
			case "wrong-registration":
				row.SetUID("other")
			case "malformed":
				row.Object["spec"] = map[string]any{"controlPlaneNamespace": int64(1)}
			}
			if _, err := home.Clusters().Update(ctx, row, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			cs.PrependReactor("get", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) {
				cm := secSetConfigMap("false")
				switch mode {
				case "wrong-name":
					cm.Name = "other"
				case "wrong-namespace":
					cm.Namespace = "private"
				case "deleting":
					now := metav1.Now()
					cm.DeletionTimestamp = &now
				case "missing-uid":
					cm.UID = ""
				case "missing-version":
					cm.ResourceVersion = ""
				case "changed-namespace":
					row.Object["spec"] = map[string]any{"controlPlaneNamespace": "replacement"}
					if _, err := home.Clusters().Update(ctx, row, metav1.UpdateOptions{}); err != nil {
						t.Error(err)
					}
				}
				return true, cm, nil
			})
			rr := doWithUser(t, mountedRootSettings(rt), http.MethodPut, "/security-settings?cluster=remote", map[string]bool{securitySettingsKey: true}, actor)
			if (rr.Code == 200) != (mode == "remote") || secSetWrites(local) || secSetWrites(cs) != (mode == "remote") {
				t.Fatalf("wrong authorization on remote policy: %d %s", rr.Code, rr.Body)
			}
		})
	}
}

func TestRootPolicyImpactRechecksEarlierRows(t *testing.T) {
	for _, mode := range []string{"both", "revoked", "hidden", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			rt, actor, home, gs := inlineTestPlacement(t, "security:rootOverrides:read", "servers:read")
			rt.Registry.SetControlPlaneNamespace(secSetNamespace)
			installRootSwitch(t, home, "true")
			ctx := t.Context()
			servers := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace)
			runAsRoot := map[string]any{"runAsUser": map[string]any{"value": int64(0)}}
			if err := unstructured.SetNestedMap(gs.Object, runAsRoot, "spec", "security"); err != nil {
				t.Fatal(err)
			}
			if _, err := servers.Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			second := gs.DeepCopy()
			second.SetName("second")
			second.SetUID("second-uid")
			if _, err := servers.Create(ctx, second, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			dyn := home.Dynamic.(*dynamicfake.FakeDynamicClient)
			want := 2
			switch mode {
			case "revoked":
				want = 0
				changed := false
				dyn.PrependReactor("get", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
					if !changed && action.(clienttesting.GetAction).GetName() == "second" {
						changed = true
						if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='servers:read'"); err != nil {
							t.Error(err)
						}
					}
					return false, nil, nil
				})
			case "hidden":
				want = 1
				if err := blockContentAction(ctx, rt, actor.ID, "server.view"); err != nil {
					t.Fatal(err)
				}
			case "incomplete":
				want = 0
				dyn.PrependReactor("list", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
					list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*gs}}
					n := int64(1)
					list.SetRemainingItemCount(&n)
					return true, list, nil
				})
			}
			rr := doWithUser(t, mountedRootSettings(rt), http.MethodGet, "/security-settings?preview=disable", nil, actor)
			var resp securitySettingsBody
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &resp) != nil || resp.RestartImpact == nil ||
				resp.RestartImpact.VisibleServers != want || mode == "incomplete" && !resp.RestartImpact.Partial ||
				strings.Contains(rr.Body.String(), gs.GetName()) || strings.Contains(rr.Body.String(), "second-uid") {
				t.Fatalf("unexpected root impact %d %s", rr.Code, rr.Body)
			}
		})
	}
}
