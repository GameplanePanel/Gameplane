//go:build envtest

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// The API server folds stringData into data. Exercise a provider switch
// against real Secret ownership, resource versions and merge patches.
func TestTunnelCreds_ProviderSwitch_Envtest(t *testing.T) {
	r, admin, _, _ := workloadEnvRoutes(t, secAuditSetup(t, kubeC))
	name := uniqueResourceName("tun")
	const ns = scope.DefaultNamespace
	servers := kubeC.Dynamic.Resource(gvrServers()).Namespace(ns)
	secrets := kubeC.Typed.CoreV1().Secrets(ns)
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gameServerAPIVersion, "kind": "GameServer",
		"metadata": map[string]any{"name": name},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
			"networking":  map[string]any{"tunnel": disabledFRP()},
		},
	}}
	created, err := servers.Create(t.Context(), gs, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	createdUID := created.GetUID()
	t.Cleanup(func() {
		_ = servers.Delete(context.Background(), name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &createdUID}})
	})
	path := "/servers/" + name + ":tunnel-credentials"
	secretName := name + "-tunnel-auth"
	expect := func(method, url string, body any, status int) {
		t.Helper()
		resp := doWithUser(t, r, method, url, body, admin)
		if resp.Code != status {
			t.Fatalf("%s %s returned %d, want %d: %s", method, url, resp.Code, status, resp.Body)
		}
	}
	switchProvider := func(want int) {
		t.Helper()
		serverPath := "/servers/" + name
		resp := doWithUser(t, r, http.MethodGet, serverPath, nil, admin)
		if resp.Code != http.StatusOK {
			t.Fatalf("read server: %d %s", resp.Code, resp.Body)
		}
		var current map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&current); err != nil {
			t.Fatal(err)
		}
		if err := unstructured.SetNestedField(current, "tailscale", "spec", "networking", "tunnel", "provider"); err != nil {
			t.Fatal(err)
		}
		expect(http.MethodPut, serverPath, current, want)
	}
	checkSecret := func(key, value string) {
		t.Helper()
		s, err := secrets.Get(t.Context(), secretName, metav1.GetOptions{})
		if err != nil || !validTunnelSecret(s, created, secretName) || len(s.StringData) != 0 || len(s.Data) != 1 || string(s.Data[key]) != value {
			t.Fatalf("expected only %s on the owned Secret: %v", key, err)
		}
	}
	expect(http.MethodPut, path, putReq{Provider: "frp", Values: map[string]string{"token": "frp-token"}}, http.StatusNoContent)
	// Both credential-first and provider-first attempts must fail while
	// the old provider remains linked.
	ts := putReq{Provider: "tailscale", Values: map[string]string{"authKey": "ts-key"}}
	expect(http.MethodPut, path, ts, http.StatusForbidden)
	switchProvider(http.StatusForbidden)
	checkSecret("token", "frp-token")
	expect(http.MethodDelete, path, nil, http.StatusNoContent)

	// Simulate an unlinked multi-provider Secret from an earlier beta.
	legacy := ownedTunnelAuthSecret(ns, name, string(created.GetUID()), map[string]string{"token": "frp-token", "authKey": "old-ts"})
	legacy.UID, legacy.ResourceVersion = "", ""
	seeded, err := secrets.Create(t.Context(), legacy, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = secrets.Delete(context.Background(), secretName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &seeded.UID}})
	})
	switchProvider(http.StatusOK)
	checkSecret("authKey", "old-ts")
	expect(http.MethodPut, path, ts, http.StatusNoContent)
	checkSecret("authKey", "ts-key")
}
