package controller

import (
	"reflect"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// A gateway Pod gets the same rule as the CIDRs: the advertised ports, and no
// second rule that could open more.
func TestReconcileNetworkPolicy_InClusterPeers(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{gameplanev1alpha1.AddToScheme, networkingv1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	gateway := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "mc"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "router"}},
	}
	r := &GameServerReconciler{
		Client: fake.NewClientBuilder().WithScheme(scheme).Build(), Scheme: scheme,
		GameIngressPolicyEnabled: true, GameIngressFromCIDRs: []string{"0.0.0.0/0"},
		GameIngressFromSelectors: []networkingv1.NetworkPolicyPeer{gateway},
	}
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "games", UID: types.UID("alpha-uid")}}
	tmpl := &gameplanev1alpha1.GameTemplate{Spec: gameplanev1alpha1.GameTemplateSpec{Ports: []gameplanev1alpha1.GamePort{
		{Name: "game", ContainerPort: 25565, Advertise: true}, {Name: "rcon", ContainerPort: 25575},
	}}}
	if err := r.reconcileNetworkPolicy(t.Context(), gs, tmpl); err != nil {
		t.Fatal(err)
	}
	var policy networkingv1.NetworkPolicy
	if err := r.Get(t.Context(), types.NamespacedName{Namespace: "games", Name: gameIngressPolicyName(gs)}, &policy); err != nil {
		t.Fatal(err)
	}
	want := []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}}, gateway}
	if len(policy.Spec.Ingress) != 1 || !reflect.DeepEqual(policy.Spec.Ingress[0].From, want) {
		t.Fatalf("unexpected sources: %+v", policy.Spec.Ingress)
	}
	if ports := policy.Spec.Ingress[0].Ports; len(ports) != 1 || ports[0].Port.IntValue() != 25565 {
		t.Fatalf("unexpected ports: %+v", ports)
	}
}
