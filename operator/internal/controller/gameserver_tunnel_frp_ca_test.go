package controller

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestFrpTunnelPassesCACertificate(t *testing.T) {
	t.Parallel()
	const ca = "-----BEGIN CERTIFICATE-----\nZm9v\n-----END CERTIFICATE-----\n"
	gs := &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "relay", Namespace: "games", UID: "uid"},
		Spec: gameplanev1alpha1.GameServerSpec{Networking: gameplanev1alpha1.GameServerNetworking{
			Tunnel: &gameplanev1alpha1.GameServerTunnel{
				Enabled: true, Provider: "frp",
				Frp: &gameplanev1alpha1.FrpTunnelSpec{ServerAddr: "relay.example"},
			},
		}},
	}
	s := wipeScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	r := &GameServerReconciler{Client: c, Scheme: s}

	// Unset, then set, then unset again: clearing the field must drop the env.
	for _, want := range []string{"", ca, ""} {
		gs.Spec.Networking.Tunnel.Frp.CACertificate = want
		if err := r.reconcileTunnel(t.Context(), gs, singlePortTemplate(true, "minecraft"), true); err != nil {
			t.Fatal(err)
		}
		var dep appsv1.Deployment
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: "games", Name: "relay-tunnel"}, &dep); err != nil {
			t.Fatal(err)
		}
		got, found := "", false
		for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
			if env.Name == "FRP_CA_CERTIFICATE" {
				got, found = env.Value, true
			}
		}
		if got != want || found != (want != "") {
			t.Errorf("FRP_CA_CERTIFICATE = %q (present %v), want %q", got, found, want)
		}
	}
}
