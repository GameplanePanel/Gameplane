package controller

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// agentOwnershipCA builds a self-signed CA with a PKCS#1 key, as Helm genCA emits.
func agentOwnershipCA(t *testing.T, cn string) ([]byte, []byte, *x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	return agentOwnershipCAWindow(t, cn, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
}

// agentOwnershipCAWindow is agentOwnershipCA with an explicit validity window.
func agentOwnershipCAWindow(t *testing.T, cn string, notBefore, notAfter time.Time) ([]byte, []byte, *x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, cert, key
}

// agentOwnershipReconciler seeds the agent CA Secret plus any extra objects.
func agentOwnershipReconciler(t *testing.T, caCertPEM, caKeyPEM []byte, extra ...client.Object) *GameServerReconciler {
	t.Helper()
	caSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-ca", Namespace: "ns"},
		Data:       map[string][]byte{"ca.crt": caCertPEM, "ca.key": caKeyPEM},
	}
	s := scrapeScheme(t)
	objs := append([]client.Object{caSecret}, extra...)
	cl := fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
	return &GameServerReconciler{
		Client:                 cl,
		Scheme:                 s,
		AgentCASecretName:      "agent-ca",
		AgentCASecretNamespace: "ns",
	}
}

func agentOwnershipGameServer() *gameplanev1alpha1.GameServer {
	return &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "srv", Namespace: "ns", UID: "gs-uid"}}
}

// A planted, unowned <gs>-agent-tls whose cert has the expected SANs and the
// current CA fingerprint annotation must not be reused, adopted or overwritten.
func TestReconcileAgentTLS_RefusesUnownedSecret(t *testing.T) {
	caCertPEM, caKeyPEM, _, _ := agentOwnershipCA(t, "current-ca")
	_, _, attackerCert, attackerKey := agentOwnershipCA(t, "attacker-ca")
	gs := agentOwnershipGameServer()
	plantedCert, plantedKey, err := signServerCert(attackerCert, attackerKey, "srv-agent", agentDNSNames(gs), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	planted := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns", Annotations: map[string]string{
			"gameplane.local/ca-fingerprint": caCertFingerprint(caCertPEM),
		}},
		Data: map[string][]byte{"tls.crt": plantedCert, "tls.key": plantedKey, "ca.crt": caCertPEM},
	}
	r := agentOwnershipReconciler(t, caCertPEM, caKeyPEM, planted)

	err = r.reconcileAgentTLS(context.Background(), gs)
	if !errors.Is(err, errAgentTLSSecretNotOwned) {
		t.Fatalf("err = %v, want errAgentTLSSecretNotOwned", err)
	}
	var got corev1.Secret
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "srv-agent-tls"}, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.OwnerReferences) != 0 || string(got.Data["tls.crt"]) != string(plantedCert) {
		t.Fatal("foreign agent TLS Secret was modified")
	}
}

// An owned Secret whose cert is not signed by the current CA is reissued even
// though its fingerprint annotation matches the current CA.
func TestReconcileAgentTLS_ReissuesOwnedCertNotChainedToCA(t *testing.T) {
	caCertPEM, caKeyPEM, _, _ := agentOwnershipCA(t, "current-ca")
	_, _, attackerCert, attackerKey := agentOwnershipCA(t, "attacker-ca")
	gs := agentOwnershipGameServer()
	badCert, badKey, err := signServerCert(attackerCert, attackerKey, "srv-agent", agentDNSNames(gs), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	owned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns", Annotations: map[string]string{
			"gameplane.local/ca-fingerprint": caCertFingerprint(caCertPEM),
		}},
		Data: map[string][]byte{"tls.crt": badCert, "tls.key": badKey, "ca.crt": caCertPEM},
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
	if string(got.Data["tls.crt"]) == string(badCert) {
		t.Fatal("cert not signed by the current CA was reused")
	}
	if !metav1.IsControlledBy(&got, gs) {
		t.Fatal("reissued Secret is not controlled by the GameServer")
	}
	block, _ := pem.Decode(got.Data["tls.crt"])
	if block == nil {
		t.Fatal("reissued tls.crt is not PEM")
	}
	caBlock, _ := pem.Decode(caCertPEM)
	caCert, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !certChainsToCA(got.Data["tls.crt"], caCert) {
		t.Fatal("reissued cert does not chain to the current CA")
	}
}

// An owned Secret holding a fresh cert signed by the current CA is reused unchanged.
func TestReconcileAgentTLS_ReusesOwnedValidSecret(t *testing.T) {
	caCertPEM, caKeyPEM, caCert, caKey := agentOwnershipCA(t, "current-ca")
	gs := agentOwnershipGameServer()
	certPEM, keyPEM, err := signAgentServerCert(caCert, caKey, gs)
	if err != nil {
		t.Fatal(err)
	}
	owned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns", Annotations: map[string]string{
			"gameplane.local/ca-fingerprint": caCertFingerprint(caCertPEM),
		}},
		Data: map[string][]byte{"tls.crt": certPEM, "tls.key": keyPEM, "ca.crt": caCertPEM},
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
	if string(got.Data["tls.crt"]) != string(certPEM) {
		t.Fatal("valid owned cert was reissued")
	}
}

// An expired agent CA must not make the operator rewrite an owned, freshly
// signed Secret on every reconcile: certChainsToCA checks the signature only,
// and leaf validity is covered by certValidFor.
func TestReconcileAgentTLS_ExpiredCAKeepsOwnedSecret(t *testing.T) {
	caCertPEM, caKeyPEM, caCert, caKey := agentOwnershipCAWindow(t, "expired-ca",
		time.Now().Add(-48*time.Hour), time.Now().Add(-time.Hour))
	gs := agentOwnershipGameServer()
	certPEM, keyPEM, err := signAgentServerCert(caCert, caKey, gs)
	if err != nil {
		t.Fatal(err)
	}
	owned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns", Annotations: map[string]string{
			"gameplane.local/ca-fingerprint": caCertFingerprint(caCertPEM),
		}},
		Data: map[string][]byte{"tls.crt": certPEM, "tls.key": keyPEM, "ca.crt": caCertPEM},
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
	if string(got.Data["tls.crt"]) != string(certPEM) {
		t.Fatal("owned Secret signed by an expired CA was reissued; every reconcile would rewrite it")
	}
}
