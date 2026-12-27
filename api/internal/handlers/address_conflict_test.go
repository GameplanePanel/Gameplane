package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const requestedIP = "192.0.2.75"

func serverWithAddressConflict(ref string) *unstructured.Unstructured {
	obj := newServerObj(scope.DefaultNamespace, "alpha")
	testObjectIdentity(obj)
	obj.SetGeneration(4)
	obj.Object["spec"].(map[string]any)["networking"] = map[string]any{"address": requestedIP, "expose": "LoadBalancer"}
	obj.Object["status"] = map[string]any{
		"conditions": []any{map[string]any{
			"type": addressAssignment, "reason": "AddressInUse", "status": "False", "observedGeneration": int64(4),
			"message": "Conflict with " + ref + " and private-workload",
		}},
		"conditionArgs": map[string]any{addressAssignment: map[string]any{
			"address": requestedIP, "server": ref, "serverUID": "forged-uid", "detail": "private-workload",
		}},
	}
	return obj
}

func TestAddressConflictRequiresIndependentHolderView(t *testing.T) {
	const extra = "another-team"
	old := scope.AllowedNamespaces
	scope.AllowedNamespaces = []string{scope.DefaultNamespace, extra}
	t.Cleanup(func() { scope.AllowedNamespaces = old })
	for _, mode := range []string{"visible", "cross-namespace", "remote", "owner-only", "blocked", "late-block", "old-generation", "tunnel", "different-address"} {
		t.Run(mode, func(t *testing.T) {
			cluster, ns, ref := scope.DefaultCluster, scope.DefaultNamespace, "production"
			if mode == "remote" {
				cluster = "remote"
			}
			if mode == "cross-namespace" || mode == "blocked" {
				ns, ref = extra, extra+"/"+ref
			}
			ctx := t.Context()
			source := serverWithAddressConflict(ref)
			if mode == "old-generation" {
				source.SetGeneration(5)
			}
			holder := newServerObj(ns, "production")
			testObjectIdentity(holder)
			holder.Object["spec"].(map[string]any)["networking"] = map[string]any{"expose": "LoadBalancer"}
			endpoint := map[string]any{"serviceAddress": requestedIP, "host": "example.test"}
			switch mode {
			case "tunnel":
				endpoint["tunnelProvider"] = "frp"
			case "different-address":
				endpoint["serviceAddress"] = "192.0.2.99"
				endpoint["host"] = requestedIP
			}
			holder.Object["status"] = map[string]any{"endpoints": []any{endpoint}}
			k := fakeKubeClient(source, holder, templateObj("minecraft", nil))
			rt := fakeWorkloadRuntime(t, k, cluster)
			if _, err := k.Typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: extra, UID: "uid-another-team"}}, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			role := "admin"
			if mode == "owner-only" {
				role = "owner-only"
				seedRole(t, rt.Store, role)
			}
			actor := workloadTestActor(t, rt.Store, "reader", role)
			stampOwner(source, httptest.NewRequestWithContext(auth.WithUser(ctx, actor), http.MethodGet, "/", nil))
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Update(ctx, source, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			id, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, ns)
			if err != nil {
				t.Fatal(err)
			}
			block := func() {
				t.Helper()
				if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
					VALUES('holder-view',?,?,?,?,?,'production','uid-production','server.view','[]')`, actor.ID, cluster, id.RegistrationUID, ns, id.NamespaceUID); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "blocked" {
				block()
			}
			var sawHolder, revoked bool
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			dyn.PrependReactor("get", "gameservers", func(a ktesting.Action) (bool, runtime.Object, error) {
				name := a.(ktesting.GetAction).GetName()
				if name == "production" {
					sawHolder = true
				}
				if mode == "late-block" && sawHolder && !revoked && name == "alpha" {
					block()
					revoked = true
				}
				return false, nil, nil
			})
			r := authenticatedWorkloadRoutes(rt, actor)
			MountOwnership(r, rt.Registry, rt.Store)
			MountFleet(r, rt.Registry, rt.Store)
			query := "?cluster=" + cluster
			check := func(path string, visible bool) {
				t.Helper()
				rec := do(t, r, http.MethodGet, path+query, nil)
				body := rec.Body.String()
				if rec.Code != http.StatusOK || !strings.Contains(body, "AddressInUse") ||
					strings.Contains(body, "private-workload") || strings.Contains(body, "forged-uid") || strings.Contains(body, "production") != visible {
					t.Fatalf("%s: %d %s", path, rec.Code, body)
				}
				if visible {
					var got unstructured.Unstructured
					if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil ||
						strAt(&got, "status", "conditionArgs", addressAssignment, "serverUID") != "uid-production" ||
						strAt(&got, "status", "conditionArgs", addressAssignment, "server") != ref {
						t.Fatalf("wrong identity in %s: %v %s", path, err, body)
					}
				}
			}
			check("/servers/alpha", mode == "visible" || mode == "cross-namespace" || mode == "remote")
			if mode == "late-block" && !revoked {
				t.Fatal("did not revoke between the holder and source reads")
			}
			if mode == "blocked" || mode == "late-block" || mode == "owner-only" {
				for _, path := range []string{"/servers", "/fleet/servers", "/users/me/servers"} {
					check(path, false)
				}
			}
		})
	}
}

func TestAddressProjectionFiltersDiagnosticsAndKeepsTheCause(t *testing.T) {
	for _, tc := range []struct{ reason, message, want string }{
		{"AddressInUse", "production", "already in use"},
		{"AllocationFailed", "production: no available IPs", "no available addresses"},
		{"AllocationFailed", "already allocated to Service in production", "could not allocate"},
		{"PoolNotFound", "production: no match", "public-pool"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			obj := serverWithAddressConflict("production")
			obj.Object["spec"].(map[string]any)["networking"].(map[string]any)["addressPool"] = "public-pool"
			status := obj.Object["status"].(map[string]any)
			condition := status["conditions"].([]any)[0].(map[string]any)
			condition["reason"], condition["message"] = tc.reason, tc.message
			restrictAddressStatus(obj)
			raw, err := json.Marshal(obj)
			if err != nil || strings.Contains(string(raw), "production") || strings.Contains(string(raw), "private-workload") ||
				!strings.Contains(condition["message"].(string), tc.want) || condition["reason"] != tc.reason {
				t.Fatalf("bad diagnostic: %v %s", err, raw)
			}
		})
	}
}
