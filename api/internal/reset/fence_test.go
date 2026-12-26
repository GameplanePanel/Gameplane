package reset

import (
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestDeploymentFenceRequiresNoRemainingPods(t *testing.T) {
	const ns = "panel"
	var replicas int32
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "gameplane-api", Namespace: ns, Generation: 2},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		Status:     appsv1.DeploymentStatus{ObservedGeneration: 2},
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: "old", Namespace: ns, Labels: map[string]string{"app.kubernetes.io/name": "gameplane-api"},
	}}
	for _, tc := range []struct {
		name       string
		replicas   int32
		observed   int64
		ready      int32
		pod, valid bool
	}{
		{"desired replicas", 1, 2, 0, false, false},
		{"controller has not observed scale", 0, 1, 0, false, false},
		{"ready replica", 0, 2, 1, false, false},
		{"remaining unready pod", 0, 2, 0, true, false},
		{"fully drained", 0, 2, 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replicas = tc.replicas
			dep.Status.ObservedGeneration, dep.Status.ReadyReplicas = tc.observed, tc.ready
			objects := []runtime.Object{dep}
			if tc.pod {
				objects = append(objects, pod)
			}
			err := VerifyDeploymentDrained(t.Context(), kubefake.NewClientset(objects...), ns)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}

func TestDeploymentFenceRejectsIncompleteStatusAndPodInventory(t *testing.T) {
	const ns = "panel"
	var zero int32
	one := int32(1)
	replicas := func(status appsv1.DeploymentStatus) *kubefake.Clientset {
		return kubefake.NewClientset(&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "gameplane-api", Namespace: ns, Generation: 1},
			Spec:       appsv1.DeploymentSpec{Replicas: &zero}, Status: status,
		})
	}
	for _, status := range []appsv1.DeploymentStatus{
		{ObservedGeneration: 1, UpdatedReplicas: 1},
		{ObservedGeneration: 1, TerminatingReplicas: &one},
	} {
		if err := VerifyDeploymentDrained(t.Context(), replicas(status), ns); err == nil {
			t.Fatalf("accepted a deployment that still reports pods: %+v", status)
		}
	}
	for _, remaining := range []int64{-1, 0, 1} {
		client := replicas(appsv1.DeploymentStatus{ObservedGeneration: 1, TerminatingReplicas: &zero})
		client.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, &corev1.PodList{ListMeta: metav1.ListMeta{RemainingItemCount: &remaining}}, nil
		})
		if err := VerifyDeploymentDrained(t.Context(), client, ns); (err == nil) != (remaining == 0) {
			t.Fatalf("remaining count %d, error %v", remaining, err)
		}
	}
}

func TestReadPrerequisitesRespectLegacyPanelCoverage(t *testing.T) {
	keys := []string{"users:manage", "users:read", "roles:read"}
	if missing := missingViews(keys); len(missing) != 0 {
		t.Fatalf("historical account and role views were not recognized: %v", missing)
	}
	if missing := missingViews(keys[:1]); len(missing) == 0 {
		t.Fatal("account management without its required reads was reported as usable")
	}
}

func TestLocalOnlyInventoryDoesNotListRegistrations(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		kube.GVRs["servers"]: "GameServerList", kube.GVRCluster: "ClusterList",
	})
	forbidden := errors.New("cluster list not granted")
	dyn.PrependReactor("list", "clusters", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, forbidden
	})
	typed := kubefake.NewClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "cluster-id"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "ns-id"}},
	)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, &kube.Client{Dynamic: dyn, Typed: typed})
	scopes, err := Observe(t.Context(), reg, "credentials", false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range scopes {
		if item.Cluster == scope.DefaultCluster && item.Namespace == scope.DefaultNamespace && item.Registration == "cluster-id" && item.NamespaceUID == "ns-id" && !item.Unknown {
			found = true
		}
	}
	if !found {
		t.Fatalf("local namespace not inventoried: %+v", scopes)
	}
	returning, err := ObserveCluster(t.Context(), reg, "credentials", scope.DefaultCluster)
	if err != nil || len(returning) != len(scopes) {
		t.Fatalf("local inventory recovery required remote registration access: %v, %+v", err, returning)
	}
	if _, err := Observe(t.Context(), reg, "credentials", true); !errors.Is(err, forbidden) {
		t.Fatalf("remote-enabled inventory failed to require registration discovery: %v", err)
	}
}
