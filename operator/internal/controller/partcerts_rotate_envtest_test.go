//go:build envtest

package controller

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
	"github.com/GameplanePanel/gameplane/pki/kubestore"
)

// TestReplaceCA_AgainstTheAPIServer runs a whole replacement with real
// optimistic locking and an operator that is behind until the test says so.
func TestReplaceCA_AgainstTheAPIServer(t *testing.T) {
	ns := newNamespace(t)
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	core := client.CoreV1()
	store := kubestore.New(client, ns)
	parts := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "gameplane-pki-parts", Namespace: ns, Labels: map[string]string{kubestore.PartsLabel: "true"}},
		Data:       map[string]string{issuer.PartsKey: `[{"role":"web","calls":true}]`},
	}
	if _, err := core.ConfigMaps(ns).Create(t.Context(), parts, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	loop, err := issuer.New(issuer.Config{
		Store: store, Namespace: ns, Interval: 50 * time.Millisecond, SettleTime: 200 * time.Millisecond,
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
	t.Cleanup(func() { cancel(); <-done })

	status := func() map[string]string {
		data, err := store.Published(context.Background(), issuer.Status)
		if err != nil {
			return nil
		}
		return data
	}
	eventually(t, func() (bool, string) { return status()["settled"] == "true", "the first certificates never settled" })
	old := status()["installCAFingerprint"]

	follow := func(generation string) {
		t.Helper()
		if err := store.Publish(t.Context(), issuer.ServerStatus, map[string]string{issuer.ServerGenerationKey: generation}); err != nil {
			t.Fatal(err)
		}
	}
	generation := func() string {
		t.Helper()
		secret, err := core.Secrets(ns).Get(t.Context(), issuer.CASecret, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[issuer.CAKeyFile])
		if err != nil {
			t.Fatal(err)
		}
		return ca.Generation()
	}
	step := func(want string) func() (bool, string) {
		return func() (bool, string) {
			got := status()
			return got["replacementStep"] == want, "step " + got["replacementStep"] + ", want " + want + ": " + got["problem"]
		}
	}

	follow("")
	secret, err := core.Secrets(ns).Get(t.Context(), issuer.CASecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secret.Annotations[issuer.ReplaceKey] = issuer.ReplaceStart
	if _, err := core.Secrets(ns).Update(t.Context(), secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, step("trust-both"))
	time.Sleep(time.Second)
	if ok, text := step("trust-both")(); !ok {
		t.Fatalf("went on while the game servers were behind: %s", text)
	}
	follow(generation())
	eventually(t, step("reissue"))
	follow(generation())
	eventually(t, step("finish"))
	if got := status()["phase"]; got != issuer.PhaseRotating {
		t.Fatalf("phase %s while the game servers still trust the old CA", got)
	}
	follow(generation())
	eventually(t, step(""))

	after := status()
	if after["phase"] != issuer.PhaseCurrent || after["installCAFingerprint"] == old {
		t.Fatalf("status %v, old CA %s", after, old)
	}
	eventually(t, func() (bool, string) {
		web, err := core.Secrets(ns).Get(context.Background(), "gameplane-pki-web", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		certs, err := pki.ParseCertificates(web.Data[pki.CAFile])
		return err == nil && len(certs) == 1, "web still trusts the old CA"
	})
}
