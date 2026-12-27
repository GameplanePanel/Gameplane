package db_test

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/controlplane"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func checkStandaloneRecovery(t *testing.T, store *db.Store, cookie reset.Credential, scopes []reset.Scope) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("standalone key custody requires Linux ACL verification")
	}
	ctx := t.Context()
	checkpoint := func() reset.RecoveryCheckpoint {
		t.Helper()
		got, err := reset.Checkpoint(ctx, store, cookie, scopes)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := json.Marshal(got); err != nil || strings.Contains(string(data), "private-") {
			t.Fatalf("standalone checkpoint exposed credentials or failed to encode: %v", err)
		}
		return got
	}
	client, err := controlplane.New(ctx, store, filepath.Join(t.TempDir(), "management.key"))
	if err != nil {
		t.Fatal(err)
	}
	secrets := client.Secrets("panel")
	secret, err := secrets.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "remote"},
		StringData: map[string]string{"kubeconfig": "private-original"},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := client.Clusters().Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "remote"},
		"spec":     map[string]any{"kubeconfigSecret": map[string]any{"name": secret.Name}},
	}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	initial := checkpoint()
	update := func() reset.RecoveryCheckpoint {
		t.Helper()
		updated, err := client.Clusters().Update(ctx, cluster, metav1.UpdateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		cluster = updated
		return checkpoint()
	}
	cluster.Object["status"] = map[string]any{"phase": "Healthy", "lastCheckTime": "2026-07-01T00:00:00Z"}
	if err := update().Verify(initial); err != nil {
		t.Fatalf("health update invalidated a matching registration: %v", err)
	}
	if err := unstructured.SetNestedField(cluster.Object, "replacement", "spec", "kubeconfigSecret", "name"); err != nil {
		t.Fatal(err)
	}
	rebound := update()
	if rebound.Verify(initial) == nil {
		t.Fatal("same UID with a different kubeconfig reference passed")
	}
	if err := unstructured.SetNestedField(cluster.Object, secret.Name, "spec", "kubeconfigSecret", "name"); err != nil {
		t.Fatal(err)
	}
	if err := update().Verify(initial); err != nil {
		t.Fatalf("returning to the approved reference did not match: %v", err)
	}
	for _, gateway := range []struct{ url, tlsSecret string }{
		{"https://first.example", "gateway-tls"},
		{"https://second.example", "gateway-tls"},
		{"https://second.example", "rotated-tls"},
	} {
		settings := map[string]any{"url": gateway.url, "tlsSecretRef": map[string]any{"name": gateway.tlsSecret}}
		if err := unstructured.SetNestedMap(cluster.Object, settings, "spec", "agentGateway"); err != nil {
			t.Fatal(err)
		}
		changed := update()
		if changed.Verify(initial) == nil {
			t.Fatal("same UID with a different gateway endpoint or TLS Secret passed")
		}
		initial = changed
	}
	secret.Data["kubeconfig"] = []byte("private-rotated")
	if _, err := secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	rotated := checkpoint()
	if rotated.Verify(initial) == nil || rotated.AuditID != initial.AuditID || rotated.AuditHash != initial.AuditHash {
		t.Fatal("rotation must invalidate the checkpoint independently of the audit head")
	}
	if err := secrets.Delete(ctx, secret.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if checkpoint().Verify(rotated) == nil {
		t.Fatal("deleted standalone Secret passed verification")
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE management_objects SET uid='mismatch' WHERE kind='clusters' AND name='remote'"); err != nil {
		t.Fatal(err)
	}
	if _, err := reset.Checkpoint(ctx, store, cookie, scopes); err == nil {
		t.Fatal("checkpoint accepted a registration with mismatched storage identity")
	}
}
