package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// reconcileOwnedAgentSecret plants an owned <gs>-agent-tls Secret with the
// given data and the current CA's fingerprint, reconciles, and returns the
// Secret as stored afterwards.
func reconcileOwnedAgentSecret(t *testing.T, caCertPEM, caKeyPEM []byte, data map[string][]byte) corev1.Secret {
	t.Helper()
	gs := agentOwnershipGameServer()
	owned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns", Annotations: map[string]string{
			"gameplane.local/ca-fingerprint": caCertFingerprint(caCertPEM),
		}},
		Data: data,
	}
	if err := controllerutil.SetControllerReference(gs, owned, scrapeScheme(t)); err != nil {
		t.Fatal(err)
	}
	r := agentOwnershipReconciler(t, caCertPEM, caKeyPEM, owned)
	if err := r.reconcileAgentTLS(context.Background(), gs); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var got corev1.Secret
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "srv-agent-tls"}, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A fresh cert signed by the current CA is still reissued when tls.key is not
// its private key: the agent could not load that pair (F13).
func TestReconcileAgentTLS_ReissuesMismatchedKey(t *testing.T) {
	caCertPEM, caKeyPEM, caCert, caKey := agentOwnershipCA(t, "current-ca")
	gs := agentOwnershipGameServer()
	certPEM, _, err := signAgentServerCert(caCert, caKey, gs)
	if err != nil {
		t.Fatal(err)
	}
	_, otherKeyPEM, err := signAgentServerCert(caCert, caKey, gs)
	if err != nil {
		t.Fatal(err)
	}

	got := reconcileOwnedAgentSecret(t, caCertPEM, caKeyPEM,
		map[string][]byte{"tls.crt": certPEM, "tls.key": otherKeyPEM, "ca.crt": caCertPEM})

	if string(got.Data["tls.crt"]) == string(certPEM) {
		t.Fatal("cert with a mismatched key was reused")
	}
	if !keyPairMatches(got.Data["tls.crt"], got.Data["tls.key"]) {
		t.Fatal("reissued tls.crt and tls.key are not a pair")
	}
}

// A corrupted tls.key makes the Secret unusable, so it is reissued (F13).
func TestReconcileAgentTLS_ReissuesCorruptKey(t *testing.T) {
	caCertPEM, caKeyPEM, caCert, caKey := agentOwnershipCA(t, "current-ca")
	certPEM, _, err := signAgentServerCert(caCert, caKey, agentOwnershipGameServer())
	if err != nil {
		t.Fatal(err)
	}

	got := reconcileOwnedAgentSecret(t, caCertPEM, caKeyPEM,
		map[string][]byte{"tls.crt": certPEM, "tls.key": []byte("not a key"), "ca.crt": caCertPEM})

	if string(got.Data["tls.crt"]) == string(certPEM) {
		t.Fatal("cert with a corrupt key was reused")
	}
	if !keyPairMatches(got.Data["tls.crt"], got.Data["tls.key"]) {
		t.Fatal("reissued tls.crt and tls.key are not a pair")
	}
}

// A valid pair whose ca.crt is not the current CA is reissued, so the agent
// trusts the CA that signs API client certificates (F13).
func TestReconcileAgentTLS_ReissuesStaleCABundle(t *testing.T) {
	caCertPEM, caKeyPEM, caCert, caKey := agentOwnershipCA(t, "current-ca")
	otherCAPEM, _, _, _ := agentOwnershipCA(t, "other-ca")
	certPEM, keyPEM, err := signAgentServerCert(caCert, caKey, agentOwnershipGameServer())
	if err != nil {
		t.Fatal(err)
	}

	got := reconcileOwnedAgentSecret(t, caCertPEM, caKeyPEM,
		map[string][]byte{"tls.crt": certPEM, "tls.key": keyPEM, "ca.crt": otherCAPEM})

	if string(got.Data["ca.crt"]) != string(caCertPEM) {
		t.Fatal("ca.crt was not replaced with the current CA")
	}
}

// A valid pair with no ca.crt at all is reissued with the current CA (F13).
func TestReconcileAgentTLS_ReissuesMissingCABundle(t *testing.T) {
	caCertPEM, caKeyPEM, caCert, caKey := agentOwnershipCA(t, "current-ca")
	certPEM, keyPEM, err := signAgentServerCert(caCert, caKey, agentOwnershipGameServer())
	if err != nil {
		t.Fatal(err)
	}

	got := reconcileOwnedAgentSecret(t, caCertPEM, caKeyPEM,
		map[string][]byte{"tls.crt": certPEM, "tls.key": keyPEM})

	if string(got.Data["ca.crt"]) != string(caCertPEM) {
		t.Fatal("missing ca.crt was not filled with the current CA")
	}
}

func TestKeyPairMatches(t *testing.T) {
	_, _, caCert, caKey := agentOwnershipCA(t, "current-ca")
	gs := agentOwnershipGameServer()
	certPEM, keyPEM, err := signAgentServerCert(caCert, caKey, gs)
	if err != nil {
		t.Fatal(err)
	}
	_, otherKeyPEM, err := signAgentServerCert(caCert, caKey, gs)
	if err != nil {
		t.Fatal(err)
	}
	if !keyPairMatches(certPEM, keyPEM) {
		t.Fatal("matching pair refused")
	}
	if keyPairMatches(certPEM, otherKeyPEM) {
		t.Fatal("mismatched pair accepted")
	}
	if keyPairMatches(certPEM, nil) {
		t.Fatal("missing key accepted")
	}
}
