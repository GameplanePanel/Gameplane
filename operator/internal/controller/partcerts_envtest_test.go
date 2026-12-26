//go:build envtest

package controller

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
	"github.com/GameplanePanel/gameplane/pki/kubestore"
)

// startPartIssuer runs an issuer against the real API server until the test
// or the returned function ends it.
func startPartIssuer(t *testing.T, client kubernetes.Interface, ns string) (*issuer.Issuer, func()) {
	t.Helper()
	loop, err := issuer.New(issuer.Config{
		Store: kubestore.New(client, ns), Namespace: ns, Interval: 100 * time.Millisecond,
		// Certificates of one hour that are renewed halfway cover the shortest
		// setting the chart accepts.
		Lifetime: time.Hour, RenewBefore: 30 * time.Minute,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = loop.Run(ctx)
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return loop, stop
}

// TestPartCertificates_IssuedRestoredAndRemoved checks against a real API
// server what a fake client cannot: optimistic locking between two issuers,
// Secret types and delete preconditions.
func TestPartCertificates_IssuedRestoredAndRemoved(t *testing.T) {
	ns := newNamespace(t)
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	secrets := client.CoreV1().Secrets(ns)
	parts := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "gameplane-pki-parts", Namespace: ns, Labels: map[string]string{kubestore.PartsLabel: "true"}},
		Data:       map[string]string{issuer.PartsKey: `[{"role":"api","serves":true,"calls":true,"dnsNames":["gameplane-api"]},{"role":"web","calls":true}]`},
	}
	if _, err := client.CoreV1().ConfigMaps(ns).Create(t.Context(), parts, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	first, stopFirst := startPartIssuer(t, client, ns)
	startPartIssuer(t, client, ns)
	usable := func(name string) func() (bool, string) {
		return func() (bool, string) {
			secret, err := secrets.Get(context.Background(), name, metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			err = pki.Check(pki.SourceFunc(func() (pki.Material, error) {
				return pki.Material{Cert: secret.Data[pki.CertFile], Key: secret.Data[pki.KeyFile], CA: secret.Data[pki.CAFile]}, nil
			}))
			if err != nil {
				return false, err.Error()
			}
			return secret.Annotations[issuer.FingerprintKey] == first.Snapshot().CAFingerprint, "signed by another CA"
		}
	}
	eventually(t, usable("gameplane-pki-api"))
	eventually(t, usable("gameplane-pki-web"))
	fingerprint := first.Snapshot().CAFingerprint

	// Both issuers see the deletion; the pair must settle on one certificate.
	for _, name := range []string{"gameplane-pki-api", issuer.CASecret} {
		if err := secrets.Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, usable("gameplane-pki-api"))
	if got := first.Snapshot().CAFingerprint; got != fingerprint {
		t.Fatalf("the deleted CA came back as %s, want %s", got, fingerprint)
	}
	stopFirst()

	// The issuer that is left follows the part list.
	parts.Data[issuer.PartsKey] = `[{"role":"api","serves":true,"calls":true,"dnsNames":["gameplane-api"]}]`
	if _, err := client.CoreV1().ConfigMaps(ns).Update(t.Context(), parts, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, string) {
		_, err := secrets.Get(context.Background(), "gameplane-pki-web", metav1.GetOptions{})
		return apierrors.IsNotFound(err), "the certificate of a removed part is still there"
	})
	status, err := client.CoreV1().ConfigMaps(ns).Get(t.Context(), issuer.Status, metav1.GetOptions{})
	if err != nil || status.Data["installCAFingerprint"] != fingerprint {
		t.Fatalf("status %v, %v", status.Data, err)
	}
}
