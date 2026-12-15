package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestWorkloadIdentityTracksNamespaceAndRegistration(t *testing.T) {
	ctx := t.Context()
	registration := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "Cluster", "metadata": map[string]any{"name": "remote", "uid": "first-registration"},
	}}
	ns := func(name, uid string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}
	}
	home := &Client{Typed: kubefake.NewClientset(ns("kube-system", "home-id")), Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), registration)}
	remote := &Client{Typed: kubefake.NewClientset(ns(scope.DefaultNamespace, "first-namespace"))}
	reg := NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, home)
	reg.SetWithUID("remote", "first-registration", remote)
	local, err := reg.ResolveWorkloadScope(ctx, scope.DefaultCluster, "*")
	if err != nil || local.RegistrationUID != "home-id" || !local.Verified() {
		t.Fatalf("local identity = %+v, %v", local, err)
	}
	wide, err := reg.ResolveWorkloadScope(ctx, "remote", "*")
	if err != nil {
		t.Fatal(err)
	}
	first, err := reg.ResolveWorkloadScope(ctx, "remote", scope.DefaultNamespace)
	if err != nil || !wide.Covers(first) {
		t.Fatalf("remote exact = %+v, %v", first, err)
	}
	nsClient := remote.Typed.CoreV1().Namespaces()
	if err := nsClient.Delete(ctx, scope.DefaultNamespace, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", scope.DefaultNamespace); err == nil {
		t.Fatal("missing namespace got an identity")
	}
	if _, err := nsClient.Create(ctx, ns(scope.DefaultNamespace, "second-namespace"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	current, err := reg.ResolveWorkloadScope(ctx, "remote", scope.DefaultNamespace)
	if err != nil || first.Covers(current) || !wide.Covers(current) {
		t.Fatalf("replacement = %+v, %v", current, err)
	}
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", "unmanaged"); err == nil {
		t.Fatal("unmanaged namespace accepted")
	}

	// The management store has changed but this replica still has the old client.
	registrations := home.Clusters()
	if err := registrations.Delete(ctx, "remote", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	registration.SetUID("second-registration")
	if _, err := registrations.Create(ctx, registration, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", "*"); err == nil {
		t.Fatal("stale remote credential client was accepted")
	}
	reg.SetWithUID("remote", "second-registration", remote)
	next, err := reg.ResolveWorkloadScope(ctx, "remote", scope.DefaultNamespace)
	if err != nil || wide.Covers(next) || !(next.Verified()) {
		t.Fatalf("new registration = %+v, %v", next, err)
	}
	reg.Remove(scope.DefaultCluster)
	if _, err := reg.ResolveWorkloadScope(ctx, scope.DefaultCluster, "*"); err == nil {
		t.Fatal("unregistered local workload accepted")
	}
}

func TestWorkloadScopeRejectsStaleCredentialReferenceAndWrongNames(t *testing.T) {
	ctx := t.Context()
	reg := NewRegistry(scope.DefaultCluster)
	remote := &Client{Typed: kubefake.NewClientset()}
	registration := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "Cluster", "metadata": map[string]any{"name": "remote", "uid": "registration"},
		"spec": map[string]any{"kubeconfigSecret": map[string]any{"name": "original"}},
	}}
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), registration)
	reg.Set(scope.DefaultCluster, &Client{Dynamic: dyn})
	op, err := reg.beginOperation(ctx, "remote")
	if err != nil {
		t.Fatal(err)
	}
	op.publish(registrationCredentials(registration), remote)
	op.finish()
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", "*"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(registration.Object, "changed", "spec", "kubeconfigSecret", "name"); err != nil {
		t.Fatal(err)
	}
	if _, err := dyn.Resource(GVRCluster).Update(ctx, registration, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", "*"); err == nil {
		t.Fatal("credential reference changed without a client refresh")
	}
	reg.SetWithUID("remote", registration.GetUID(), remote)
	remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "sibling", UID: "different"}}, nil
	})
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", scope.DefaultNamespace); err == nil {
		t.Fatal("accepted another namespace")
	}
	dyn.PrependReactor("get", "clusters", func(ktesting.Action) (bool, runtime.Object, error) {
		obj := registration.DeepCopy()
		obj.SetName("another")
		return true, obj, nil
	})
	if _, err := reg.RegistrationUID(ctx, "remote"); err == nil {
		t.Fatal("accepted another registration")
	}
	if _, err := reg.ResolveWorkloadScope(ctx, "remote", "*"); err == nil {
		t.Fatal("accepted incorrect workload registration")
	}
}

func TestRegistrationIdentityRejectsReplacedBackend(t *testing.T) {
	for _, cl := range []string{"local", "remote"} {
		for _, operation := range []string{"registration", "scope"} {
			t.Run(cl+"/"+operation, func(t *testing.T) {
				reg := NewRegistry(scope.DefaultCluster)
				dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
				typed := kubefake.NewClientset()
				reg.Set(scope.DefaultCluster, &Client{Typed: typed, Dynamic: dyn})
				reg.SetWithUID("remote", "registration", &Client{Typed: kubefake.NewClientset()})
				typed.PrependReactor("get", "namespaces", func(ktesting.Action) (bool, runtime.Object, error) {
					reg.Set(scope.DefaultCluster, &Client{Typed: kubefake.NewClientset()})
					return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "original"}}, nil
				})
				dyn.PrependReactor("get", "clusters", func(ktesting.Action) (bool, runtime.Object, error) {
					reg.SetManagement(&Client{Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())})
					row := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "remote", "uid": "registration"}}}
					return true, row, nil
				})
				if operation == "registration" {
					if uid, err := reg.RegistrationUID(t.Context(), cl); uid != "" || err == nil {
						t.Fatalf("accepted identity %q from replaced backend", uid)
					}
				} else if id, err := reg.ResolveWorkloadScope(t.Context(), cl, "*"); err == nil || id.Verified() {
					t.Fatalf("accepted scope %+v from replaced backend", id)
				}
			})
		}
	}
}
