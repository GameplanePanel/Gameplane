package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestDedicatedCredentialChecksIdentityAndPurpose(t *testing.T) {
	const feature = "gameplane.local/auth-provider"
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: "panel", Name: "identity", UID: "uid", ResourceVersion: "1",
		Labels:          map[string]string{feature: "true"},
		OwnerReferences: []metav1.OwnerReference{{Kind: "ExternalSecret"}},
	}}
	valid := func(s *corev1.Secret) bool { return DedicatedCredential(s, "panel", "identity", feature) }
	if !valid(secret) || secret.Labels[feature] != "true" || valid(nil) {
		t.Fatal("a dedicated external credential must remain readable and unchanged")
	}
	for name, change := range map[string]func(*corev1.Secret){
		"cross-namespace":     func(s *corev1.Secret) { s.Namespace = "elsewhere" },
		"wrong name":          func(s *corev1.Secret) { s.Name = "other" },
		"missing UID":         func(s *corev1.Secret) { s.UID = "" },
		"missing revision":    func(s *corev1.Secret) { s.ResourceVersion = "" },
		"terminating":         func(s *corev1.Secret) { when := metav1.Now(); s.DeletionTimestamp = &when },
		"missing purpose":     func(s *corev1.Secret) { s.Labels = nil },
		"conflicting purpose": func(s *corev1.Secret) { s.Labels["gameplane.local/notification-sink"] = "false" },
		"dns":                 func(s *corev1.Secret) { s.Labels["gameplane.io/dns-credentials"] = "" },
		"service token":       func(s *corev1.Secret) { s.Type = corev1.SecretTypeServiceAccountToken },
		"server owner": func(s *corev1.Secret) {
			s.OwnerReferences = append(s.OwnerReferences, metav1.OwnerReference{Kind: "GameServer"})
		},
		"console": func(s *corev1.Secret) { s.Annotations = map[string]string{"gameplane.local/rcon-server-id": ""} },
	} {
		t.Run(name, func(t *testing.T) {
			s := secret.DeepCopy()
			change(s)
			if valid(s) {
				t.Fatal("accepted another service's credential")
			}
		})
	}
	t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", secret.Name)
	if valid(secret) || CredentialNameAllowed(secret.Name) || CredentialNameAllowed("gameplane-agent-ca") {
		t.Fatal("reserved infrastructure credential accepted")
	}
}
