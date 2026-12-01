package controller

import (
	"context"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// TestCertChainsToCA_RejectsNonCertificateInput covers the PEM-decode-nil and
// certificate-parse-error returns of certChainsToCA, and checks that a leaf
// signed by the CA is still accepted.
func TestCertChainsToCA_RejectsNonCertificateInput(t *testing.T) {
	_, _, caCert, caKey := agentOwnershipCA(t, "coverage-ca")

	if certChainsToCA([]byte("not pem"), caCert) {
		t.Fatal("non-PEM input reported as chaining to the CA")
	}
	garbage := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not der")})
	if certChainsToCA(garbage, caCert) {
		t.Fatal("PEM block with an unparsable certificate reported as chaining to the CA")
	}

	leafPEM, _, err := signServerCert(caCert, caKey, "coverage-agent", []string{"coverage"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !certChainsToCA(leafPEM, caCert) {
		t.Fatal("leaf signed by the CA reported as not chaining to it")
	}
}

// TestReconcileAgentTLS_RecordsForeignSecretEventWithoutSecretData drives the
// foreign-Secret branch with an EventRecorder set (recordAgentTLSSecretForeign
// body) and asserts exactly one Warning event that carries no Secret contents.
func TestReconcileAgentTLS_RecordsForeignSecretEventWithoutSecretData(t *testing.T) {
	caCertPEM, caKeyPEM, _, _ := agentOwnershipCA(t, "current-ca")
	_, _, attackerCert, attackerKey := agentOwnershipCA(t, "attacker-ca")
	gs := agentOwnershipGameServer()
	plantedCert, plantedKey, err := signServerCert(attackerCert, attackerKey, "srv-agent", agentDNSNames(gs), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	planted := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns"},
		Data:       map[string][]byte{"tls.crt": plantedCert, "tls.key": plantedKey},
	}
	r := agentOwnershipReconciler(t, caCertPEM, caKeyPEM, planted)
	rec := events.NewFakeRecorder(8)
	r.EventRecorder = rec

	err = r.reconcileAgentTLS(context.Background(), gs)
	if !errors.Is(err, errAgentTLSSecretNotOwned) {
		t.Fatalf("err = %v, want errAgentTLSSecretNotOwned", err)
	}

	var evs []string
	for drained := false; !drained; {
		select {
		case ev := <-rec.Events:
			evs = append(evs, ev)
		default:
			drained = true
		}
	}
	if len(evs) != 1 {
		t.Fatalf("recorded %d events, want exactly 1: %q", len(evs), evs)
	}
	if !strings.HasPrefix(evs[0], "Warning AgentTLSSecretNotOwned ") {
		t.Fatalf("event = %q, want a Warning AgentTLSSecretNotOwned event", evs[0])
	}
	if !strings.Contains(evs[0], "srv-agent-tls") {
		t.Fatalf("event = %q, want it to name the Secret", evs[0])
	}
	if strings.Contains(evs[0], "BEGIN") {
		t.Fatalf("event leaks Secret PEM contents: %q", evs[0])
	}

	var got corev1.Secret
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "srv-agent-tls"}, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.OwnerReferences) != 0 || string(got.Data["tls.crt"]) != string(plantedCert) {
		t.Fatal("foreign agent TLS Secret was modified")
	}
}

// TestReconcileAgentTLS_ForeignSecretAppearingBeforeWriteIsNotOverwritten makes
// the first Get of <gs>-agent-tls return NotFound while the foreign Secret
// exists, so the CreateOrUpdate mutate closure sees the foreign object. That
// hits the ownership re-check (mutate error) and the errors.Is branch that
// records the event after the upsert.
func TestReconcileAgentTLS_ForeignSecretAppearingBeforeWriteIsNotOverwritten(t *testing.T) {
	caCertPEM, caKeyPEM, _, _ := agentOwnershipCA(t, "current-ca")
	_, _, attackerCert, attackerKey := agentOwnershipCA(t, "attacker-ca")
	gs := agentOwnershipGameServer()
	plantedCert, plantedKey, err := signServerCert(attackerCert, attackerKey, "srv-agent", agentDNSNames(gs), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	planted := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "srv-agent-tls", Namespace: "ns"},
		Data:       map[string][]byte{"tls.crt": plantedCert, "tls.key": plantedKey},
	}
	r := agentOwnershipReconciler(t, caCertPEM, caKeyPEM, planted)
	base, ok := r.Client.(client.WithWatch)
	if !ok {
		t.Fatal("fake client does not implement client.WithWatch")
	}
	rec := events.NewFakeRecorder(8)
	r.EventRecorder = rec

	agentTLSGets := 0
	r.Client = interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Namespace == "ns" && key.Name == "srv-agent-tls" {
				agentTLSGets++
				if agentTLSGets == 1 {
					// Pretend the Secret did not exist when the reconciler first looked.
					return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
				}
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})

	err = r.reconcileAgentTLS(context.Background(), gs)
	if !errors.Is(err, errAgentTLSSecretNotOwned) {
		t.Fatalf("err = %v, want errAgentTLSSecretNotOwned", err)
	}
	if agentTLSGets != 2 {
		t.Fatalf("agent TLS Secret Gets = %d, want 2 (initial lookup, then CreateOrUpdate's read)", agentTLSGets)
	}

	var evs []string
	for drained := false; !drained; {
		select {
		case ev := <-rec.Events:
			evs = append(evs, ev)
		default:
			drained = true
		}
	}
	if len(evs) != 1 || !strings.HasPrefix(evs[0], "Warning AgentTLSSecretNotOwned ") {
		t.Fatalf("events = %q, want exactly one Warning AgentTLSSecretNotOwned", evs)
	}

	var got corev1.Secret
	if err := base.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "srv-agent-tls"}, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.OwnerReferences) != 0 || string(got.Data["tls.crt"]) != string(plantedCert) {
		t.Fatal("foreign agent TLS Secret was overwritten after the race")
	}
}
