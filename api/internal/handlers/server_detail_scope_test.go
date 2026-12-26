package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestServerDetailRefreshScopeReads(t *testing.T) {
	for _, tc := range []struct {
		name, cluster, path string
		scopeReads          int
	}{
		{"local", scope.DefaultCluster, "/servers/alpha", 3},
		{"remote", "remote", "/servers/alpha", 4},
		{"template", scope.DefaultCluster, "/servers/alpha/template", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs := serverWithConfig("alpha", plainConfig())
			testObjectIdentity(gs)
			k := fakeKubeClient(gs, redactTemplate())
			rt := fakeWorkloadRuntime(t, k, tc.cluster)
			actor := workloadTestActor(t, rt.Store, "reader", "admin")
			r := authenticatedWorkloadRoutes(rt, actor)
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			var servers, templates int
			dyn.PrependReactor("get", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				servers++
				if servers == 2 {
					live := gs.DeepCopy()
					live.SetResourceVersion("2")
					return true, live, nil
				}
				return false, nil, nil
			})
			dyn.PrependReactor("get", "gametemplates", func(ktesting.Action) (bool, runtime.Object, error) {
				templates++
				if templates == 2 {
					live := redactTemplate()
					fields := live.Object["spec"].(map[string]any)["configSchema"].([]any)
					fields[0].(map[string]any)["type"] = "password"
					return true, live, nil
				}
				return false, nil, nil
			})
			got := do(t, r, http.MethodGet, tc.path+"?cluster="+tc.cluster, nil)
			if got.Code != http.StatusOK || servers != 2 || templates != 2 {
				t.Fatalf("status %d, server reads %d, template reads %d", got.Code, servers, templates)
			}
			assertNoSecretLeak(t, got.Body.String())
			if tc.path == "/servers/alpha" {
				var live unstructured.Unstructured
				if err := json.Unmarshal(got.Body.Bytes(), &live); err != nil || live.GetUID() != gs.GetUID() ||
					live.GetResourceVersion() != "2" || strAt(&live, "spec", "config", "MOTD") != configRedactedMarker {
					t.Fatalf("response missed the live server or its new password classification: %v", err)
				}
			}
			var registration, namespace int
			for _, a := range k.Typed.(*kubefake.Clientset).Actions() {
				if a.Matches("get", "namespaces") {
					switch a.(ktesting.GetAction).GetName() {
					case metav1.NamespaceSystem:
						registration++
					case scope.DefaultNamespace:
						namespace++
					}
				}
			}
			for _, a := range rt.Registry.Management().Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
				if a.Matches("get", "clusters") && a.(ktesting.GetAction).GetName() == tc.cluster {
					registration++
				}
			}
			if registration != tc.scopeReads || namespace != tc.scopeReads {
				t.Fatalf("got %d registration and %d namespace reads, want %d each", registration, namespace, tc.scopeReads)
			}
		})
	}
}

func TestServerDetailRejectsLocalIdentityReplacement(t *testing.T) {
	for _, replaced := range []string{"server", metav1.NamespaceSystem, scope.DefaultNamespace} {
		t.Run(replaced, func(t *testing.T) {
			k := fakeKubeClient(serverWithConfig("alpha", plainConfig()), redactTemplate())
			rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
			actor := workloadTestActor(t, rt.Store, "reader", "admin")
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			var templates int
			changed := false
			dyn.PrependReactor("get", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				if replaced == "server" && templates == 1 {
					changed = true
					live := serverWithConfig("alpha", plainConfig())
					live.SetUID("replacement")
					return true, live, nil
				}
				return false, nil, nil
			})
			dyn.PrependReactor("get", "gametemplates", func(ktesting.Action) (bool, runtime.Object, error) {
				templates++
				return false, nil, nil
			})
			k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
				if templates == 2 && a.(ktesting.GetAction).GetName() == replaced {
					changed = true
					return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: replaced, UID: "replacement"}}, nil
				}
				return false, nil, nil
			})
			got := do(t, authenticatedWorkloadRoutes(rt, actor), http.MethodGet, "/servers/alpha", nil)
			if replaced == "server" && templates != 1 {
				t.Fatal("read a replacement server's template")
			}
			if !changed || got.Code != http.StatusNotFound || strings.Contains(got.Body.String(), "hello") || strings.Contains(got.Body.String(), "uid-alpha") {
				t.Fatalf("scope replacement observed=%v, status=%d, body=%s", changed, got.Code, got.Body)
			}
			assertNoSecretLeak(t, got.Body.String())
		})
	}
}

func TestServerDetailRefreshCannotOutliveAdmission(t *testing.T) {
	k := fakeKubeClient(serverWithConfig("alpha", plainConfig()), redactTemplate())
	rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
	actor := workloadTestActor(t, rt.Store, "reader", "admin")
	var detached context.Context
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		detached = context.WithoutCancel(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	r := testRuntimeSession(rt, actor)(rbac.MiddlewareWithServerAccess(rt, nil)(handler))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/alpha", nil))
	if rec.Code != http.StatusNoContent || detached == nil {
		t.Fatal("server detail was not admitted")
	}
	b, ok := access.ServerFrom(detached)
	if !ok || b.ReadCurrent == nil {
		t.Fatal("missing detail binding")
	}
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	interrupted := false
	dyn.PrependReactor("get", "gametemplates", func(ktesting.Action) (bool, runtime.Object, error) {
		interrupted = true
		cancel()
		return false, nil, nil
	})
	if _, ok := b.ReadCurrent(detached); !interrupted || ok {
		t.Fatal("a detached callback completed after admission ended during the read")
	}
	before := len(dyn.Actions())
	if _, ok := b.ReadCurrent(detached); ok || len(dyn.Actions()) != before {
		t.Fatal("a detached callback reused a completed admission")
	}
}
