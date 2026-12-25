//go:build envtest

package controller

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// TestFrpTunnelCACertificateValidation checks the CRD rule: certificates are
// accepted, anything without one or with a private key is refused.
func TestFrpTunnelCACertificateValidation(t *testing.T) {
	const (
		cert = "-----BEGIN CERTIFICATE-----\nZm9v\n-----END CERTIFICATE-----\n"
		key  = "-----BEGIN EC PRIVATE KEY-----\nZm9v\n-----END EC PRIVATE KEY-----\n"
	)
	ns := newNamespace(t)
	for _, tc := range []struct {
		name, ca string
		valid    bool
	}{
		{"unset", "", true},
		{"certificate", cert, true},
		{"bundle", cert + cert, true},
		{"not a certificate", "hello", false},
		{"certificate and private key", cert + key, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs := &gameplanev1alpha1.GameServer{
				ObjectMeta: metav1.ObjectMeta{Name: uniqueName("frp-ca"), Namespace: ns},
				Spec: gameplanev1alpha1.GameServerSpec{
					TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: "frp-ca-template"},
					Networking: gameplanev1alpha1.GameServerNetworking{Tunnel: &gameplanev1alpha1.GameServerTunnel{
						Provider: "frp",
						Frp: &gameplanev1alpha1.FrpTunnelSpec{
							ServerAddr:    "frp.example.com",
							ServerPort:    7000,
							CACertificate: tc.ca,
							RemotePorts:   []gameplanev1alpha1.RemotePortMapping{{Name: "game", RemotePort: 30000}},
						},
					}},
				},
			}
			err := k8sClient.Create(context.Background(), gs)
			if err == nil {
				deleteCleanup(t, gs)
			}
			if tc.valid && err != nil {
				t.Fatalf("create: %v", err)
			}
			if !tc.valid && !apierrors.IsInvalid(err) {
				t.Fatalf("create error = %v, want Invalid", err)
			}
		})
	}
}
