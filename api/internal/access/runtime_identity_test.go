package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestRuntimeRejectsMissingClientsAndUnverifiedObjects(t *testing.T) {
	ctx := t.Context()
	cl, ns := scope.DefaultCluster, scope.DefaultNamespace
	var rt Runtime
	assertUnresolved := func(reason string) {
		t.Helper()
		if _, err := rt.Resolve(ctx, cl, ns, "arena"); err == nil {
			t.Fatalf("resolved server with %s", reason)
		}
		if _, err := rt.InstalledTemplate(ctx, cl, "sample", ""); err == nil {
			t.Fatalf("resolved template with %s", reason)
		}
	}
	assertUnresolved("no registry")
	rt.Registry = kube.NewRegistry(cl)
	k := &kube.Client{Typed: kubefake.NewClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "namespace"}},
	)}
	rt.Registry.Set(cl, k)
	assertUnresolved("no dynamic client")
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	k.Dynamic = client
	client.PrependReactor("get", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, nil
	})
	assertUnresolved("empty object response")
	client.PrependReactor("get", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		obj := &unstructured.Unstructured{}
		obj.SetName(action.(clienttesting.GetAction).GetName())
		obj.SetUID("server")
		obj.SetNamespace(ns)
		return true, obj, nil
	})
	if _, err := rt.InstalledTemplate(ctx, cl, "sample", ""); err == nil {
		t.Fatal("namespaced installation counted as a cluster template")
	}
	if _, err := rt.Resolve(ctx, cl, ns, ""); err == nil {
		t.Fatal("empty server name resolved")
	}
	if server, err := rt.Resolve(ctx, cl, ns, "arena"); err != nil || server.Target.UID != "server" {
		t.Fatalf("verified server unavailable: %+v %v", server, err)
	}
}
