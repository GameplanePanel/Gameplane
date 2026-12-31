//go:build envtest

package handlers

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A real API server has no pool CRD here, as on a cluster whose address
// manager was removed: both Cilium versions answer 404 and typing remains.
func TestClusterChoicesEnv_MissingPoolKindsLeaveTyping(t *testing.T) {
	ns := uniqueResourceName("pools")
	if _, err := kubeC.Typed.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, kubeC)
	reg.SetControlPlaneNamespace(ns)
	id := scope.WorkloadIdentity{Cluster: scope.DefaultCluster, Namespace: scope.DefaultNamespace}
	if got := addressPools(t.Context(), reg, kubeC, id); got.Manager != addressManagerUnknown || got.Available {
		t.Fatalf("without the ConfigMap: %+v", got)
	}
	maps := kubeC.Typed.CoreV1().ConfigMaps(ns)
	cm, err := maps.Create(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: addressManagerConfigMap}, Data: map[string]string{"manager": addressManagerNone}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := addressPools(t.Context(), reg, kubeC, id); got.Manager != addressManagerNone || !got.Available || !slices.Equal(choiceNames(got.clusterChoices), []string{}) {
		t.Fatalf("no address manager: %+v", got)
	}
	for _, manager := range []string{addressManagerMetalLB, addressManagerCilium} {
		cm.Data["manager"] = manager
		if cm, err = maps.Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := addressPools(t.Context(), reg, kubeC, id); got.Manager != manager || got.Available || got.Items == nil {
			t.Fatalf("%s without its kinds: %+v", manager, got)
		}
	}
}
