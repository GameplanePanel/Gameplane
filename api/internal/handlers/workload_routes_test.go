package handlers

import (
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func seedWorkloadNamespaces(t *testing.T, k *kube.Client, id string) {
	t.Helper()
	for name, uid := range map[string]string{metav1.NamespaceSystem: id + "-generation", scope.DefaultNamespace: "uid-" + scope.DefaultNamespace} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}
		if _, err := k.Typed.CoreV1().Namespaces().Create(t.Context(), ns, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

// Add the identities that a Kubernetes API server assigns on creation. Keep
// the original client, including any injected race or error reactors.
func fakeWorkloadRuntime(t *testing.T, k *kube.Client, cluster string) *access.Runtime {
	t.Helper()
	reg := clusterTestRegistry(k)
	if cluster != scope.DefaultCluster {
		reg = bindingTestRegistry()
		reg.SetWithUID(cluster, types.UID(cluster+"-generation"), k)
	}
	seedWorkloadNamespaces(t, k, cluster)
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	seedWorkloadObjectIdentities(t, dyn)
	dyn.PrependReactor("create", "*", func(a clienttesting.Action) (bool, runtime.Object, error) {
		u := a.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured)
		testObjectIdentity(u)
		return false, nil, nil
	})
	return &access.Runtime{Store: newTestStore(t), Registry: reg}
}

func seedWorkloadObjectIdentities(t *testing.T, dyn *dynamicfake.FakeDynamicClient) {
	t.Helper()
	seed := func(resource, ns, name string) *unstructured.Unstructured {
		gvr := kube.GVRs[resource]
		obj, err := dyn.Tracker().Get(gvr, ns, name)
		if err != nil {
			return nil
		}
		u := obj.(*unstructured.Unstructured)
		testObjectIdentity(u)
		if err := dyn.Tracker().Update(gvr, u, ns); err != nil {
			t.Fatal(err)
		}
		return u
	}
	name := "minecraft"
	if gs := seed("servers", scope.DefaultNamespace, "alpha"); gs != nil {
		if ref := strAt(gs, "spec", "templateRef", "name"); ref != "" {
			name = ref
		}
	}
	seed("templates", "", name)
}

func testObjectIdentity(u *unstructured.Unstructured) {
	if u.GetUID() == "" {
		u.SetUID(types.UID("uid-" + u.GetName()))
	}
	if u.GetResourceVersion() == "" {
		u.SetResourceVersion("1")
	}
}

func authenticatedWorkloadRoutes(rt *access.Runtime, actor *auth.User) *chi.Mux {
	r := chi.NewRouter()
	r.Use(testRuntimeSession(rt, actor))
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountLifecycle(r, rt.Registry)
	MountResources(r, rt.Registry, rt.Store)
	return r
}

func serverPermissionRoutes(t *testing.T, k *kube.Client) (*chi.Mux, *auth.User, *auth.User) {
	t.Helper()
	rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
	seedRole(t, rt.Store, "server-writer", "templates:read", "servers:read", "servers:write")
	admin := workloadTestActor(t, rt.Store, "alice", "admin")
	writer := workloadTestActor(t, rt.Store, "bob", "server-writer")
	return authenticatedWorkloadRoutes(rt, nil), admin, writer
}

func adminWorkloadRoutes(t *testing.T, k *kube.Client) *chi.Mux {
	t.Helper()
	rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
	return authenticatedWorkloadRoutes(rt, workloadTestActor(t, rt.Store, "workload-admin", "admin"))
}

func recoveryTestRouter(t *testing.T, k *kube.Client) *chi.Mux {
	t.Helper()
	server := fleetObject("GameServer", scope.DefaultNamespace, "alpha", "u1")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Create(t.Context(), server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return adminWorkloadRoutes(t, k)
}
