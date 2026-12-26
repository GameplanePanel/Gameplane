package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func newGameServer(ns, name string) *unstructured.Unstructured {
	gs := gameServerWithTunnel(ns, name, "test-uid-12345", "frp")
	gs.Object["spec"].(map[string]any)["networking"].(map[string]any)["tunnel"] = disabledFRP()
	return gs
}

func assignCreatedSecretIdentity(k *kube.Client) {
	k.Typed.(*kubefake.Clientset).PrependReactor("create", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
		secret := a.(ktesting.CreateAction).GetObject().(*corev1.Secret)
		if secret.UID == "" {
			secret.UID = types.UID("uid-" + secret.Name)
			secret.ResourceVersion = "1"
		}
		return false, nil, nil
	})
}

func newTunnelCredsRouter(t *testing.T, k *kube.Client) *chi.Mux {
	t.Helper()
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), redactTemplate(), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	assignCreatedSecretIdentity(k)
	rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
	r := authenticatedWorkloadRoutes(rt, workloadTestActor(t, rt.Store, "tunnel-admin", "admin"))
	MountTunnelCredentials(r, rt.Registry)
	return r
}

func checkTunnelStatus(t *testing.T, raw []byte, configured, replace, remove bool) {
	t.Helper()
	var got map[string]bool
	want := map[string]bool{"configured": configured, "canReplace": replace, "canRemove": remove}
	if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("credential status %s, want only %v", raw, want)
	}
}

func checkStableTunnelStatus(t *testing.T, h http.Handler, path string, configured, replace, remove bool) {
	t.Helper()
	var first []byte
	for i := range 20 {
		status, raw := doTunnelReq(t, h, http.MethodGet, path, nil)
		if status != http.StatusOK {
			t.Fatalf("GET #%d status %d, body %s", i+1, status, raw)
		}
		checkTunnelStatus(t, raw, configured, replace, remove)
		if i == 0 {
			first = raw
		} else if !bytes.Equal(raw, first) {
			t.Fatalf("GET #%d changed from %s to %s", i+1, first, raw)
		}
	}
}

func tunnelWithReference(t *testing.T, ref string, enabled bool) *unstructured.Unstructured {
	t.Helper()
	gs := newGameServer(scope.DefaultNamespace, "test-server")
	tunnel := disabledFRP()
	tunnel["enabled"] = enabled
	tunnel["credentialsSecretRef"] = map[string]any{"name": ref}
	if err := unstructured.SetNestedMap(gs.Object, tunnel, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	return gs
}

func savedTunnelFixture(t *testing.T, enabled bool) *kube.Client {
	t.Helper()
	gs := tunnelWithReference(t, "test-server-tunnel-auth", enabled)
	k := fakeKubeClient(gs)
	secret := ownedTunnelAuthSecret(gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), map[string]string{"token": "my-token"})
	if _, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return k
}

func doTunnelReq(t *testing.T, h http.Handler, method, path string, body any) (int, []byte) {
	t.Helper()
	var buf io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		buf = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, path, buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	bodyOut, _ := io.ReadAll(rr.Body)
	return rr.Code, bodyOut
}

// syncSecretData populates Secret.Data from Secret.StringData.
// The fake typed client doesn't automatically convert StringData to Data like
// the production Kubernetes API does, so tests must do this manually when
// they need the handler to read from Data (e.g., in GET handlers that check keys).
func syncSecretData(t *testing.T, k *kube.Client, ns, secretName string) {
	t.Helper()
	secret, err := k.Typed.CoreV1().Secrets(ns).Get(context.Background(), secretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret for sync: %v", err)
	}
	if secret.Data == nil {
		secret.Data = make(map[string][]byte)
	}
	for key, val := range secret.StringData {
		secret.Data[key] = []byte(val)
	}
	_, err = k.Typed.CoreV1().Secrets(ns).Update(context.Background(), secret, metav1.UpdateOptions{})
	if err != nil {
		t.Fatalf("update secret: %v", err)
	}
}

func TestTunnelCreds_PutFrp(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "my-secret-token"},
	}
	status, respBody := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204; body=%s", status, respBody)
	}

	// Verify Secret was created with the correct keys.
	secret, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if secret.StringData["token"] != "my-secret-token" {
		t.Fatalf("secret token = %q, want %q", secret.StringData["token"], "my-secret-token")
	}

	// Verify Secret has owner reference.
	if len(secret.OwnerReferences) == 0 {
		t.Fatal("secret missing owner reference")
	}
	if secret.OwnerReferences[0].Name != "test-server" {
		t.Fatalf("owner name = %q, want test-server", secret.OwnerReferences[0].Name)
	}

	// Verify GameServer was patched with credentialsSecretRef.
	updated, err := k.Dynamic.Resource(kube.GVRs["servers"]).
		Namespace("gameplane-games").
		Get(context.Background(), "test-server", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated server: %v", err)
	}
	secretRef, ok, _ := getNestedString(updated.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if !ok || secretRef != "test-server-tunnel-auth" {
		t.Fatalf("credentialsSecretRef = %q (ok=%v), want test-server-tunnel-auth", secretRef, ok)
	}
}

func TestTunnelCredentialChangesPinTheDisplayedServer(t *testing.T) {
	gs := newGameServer(scope.DefaultNamespace, "test-server")
	gs.SetResourceVersion("7")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)
	path := "/servers/test-server:tunnel-credentials"
	body := putReq{Provider: "frp", Values: map[string]string{"token": "reviewed"}}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if status, _ := doTunnelReq(t, router, method, path+"?expectedUid=replacement", body); status != 404 {
			t.Fatalf("%s replacement returned %d", method, status)
		}
		if status, _ := doTunnelReq(t, router, method, path+"?expectedUid=test-uid-12345&resourceVersion=6", body); status != 409 {
			t.Fatalf("%s stale version returned %d", method, status)
		}
	}
	secrets, err := k.Typed.CoreV1().Secrets(scope.DefaultNamespace).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 0 {
		t.Fatal("rejected credential change wrote a Secret", err)
	}
	if status, _ := doTunnelReq(t, router, http.MethodPut, path+"?expectedUid=test-uid-12345&resourceVersion=7", body); status != 204 {
		t.Fatal("current credential change", status)
	}
}

func TestTunnelCreds_PutTailscale(t *testing.T) {
	gs := newGameServer("gameplane-games", "ts-server")
	if err := unstructured.SetNestedMap(gs.Object, map[string]any{"provider": "tailscale", "enabled": false}, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	body := putReq{
		Provider: "tailscale",
		Values:   map[string]string{"authKey": "tskey-client-xxxxx"},
	}
	status, _ := doTunnelReq(t, router, "PUT", "/servers/ts-server:tunnel-credentials", body)
	if status != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204", status)
	}

	secret, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "ts-server-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if secret.StringData["authKey"] != "tskey-client-xxxxx" {
		t.Fatalf("secret authKey mismatch")
	}
}

func TestTunnelCreds_PutPlayit(t *testing.T) {
	gs := newGameServer("gameplane-games", "playit-server")
	if err := unstructured.SetNestedMap(gs.Object, map[string]any{"provider": "playit", "enabled": false}, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	body := putReq{
		Provider: "playit",
		Values:   map[string]string{"secretKey": "pk_live_xxxxx"},
	}
	status, _ := doTunnelReq(t, router, "PUT", "/servers/playit-server:tunnel-credentials", body)
	if status != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204", status)
	}

	secret, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "playit-server-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if secret.StringData["secretKey"] != "pk_live_xxxxx" {
		t.Fatalf("secret secretKey mismatch")
	}
}

func TestTunnelCreds_PutWrongKeys(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// frp expects "token", not "apiKey"
	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"apiKey": "wrong-key"},
	}
	status, respBody := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusBadRequest {
		t.Fatalf("PUT with wrong keys should fail, got %d", status)
	}
	if !bytes.Contains(respBody, []byte("missing required key")) {
		t.Fatalf("error should mention missing key, got: %s", respBody)
	}
}

func TestTunnelCreds_PutEmptyValue(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": ""},
	}
	status, respBody := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusBadRequest {
		t.Fatalf("PUT with empty value should fail, got %d", status)
	}
	if !bytes.Contains(respBody, []byte("empty value")) {
		t.Fatalf("error should mention empty value, got: %s", respBody)
	}
}

func TestTunnelCreds_PutUnknownProvider(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	body := putReq{
		Provider: "wireguard",
		Values:   map[string]string{"key": "value"},
	}
	status, respBody := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusBadRequest {
		t.Fatalf("PUT with unknown provider should fail, got %d", status)
	}
	if !bytes.Contains(respBody, []byte("unknown provider")) {
		t.Fatalf("error should mention unknown provider, got: %s", respBody)
	}
}

func TestTunnelCreds_PutUpsert(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// First PUT
	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "token-v1"},
	}
	status, _ := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusNoContent {
		t.Fatalf("first PUT failed: %d", status)
	}

	secret, _ := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if secret.StringData["token"] != "token-v1" {
		t.Fatalf("first token = %q, want token-v1", secret.StringData["token"])
	}

	// Second PUT to update (rotation)
	body2 := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "token-v2"},
	}
	status, _ = doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body2)
	if status != http.StatusNoContent {
		t.Fatalf("second PUT failed: %d", status)
	}

	// Verify the rotated value is present in the Secret.
	secret, _ = k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if secret.StringData["token"] != "token-v2" {
		t.Fatalf("rotated token = %q, want token-v2", secret.StringData["token"])
	}
}

// TestTunnelCreds_RotationPreservesExtraFields verifies that PUT rotation via
// the create-then-patch pattern preserves fields an admin may have added.
func TestTunnelCreds_RotationPreservesExtraFields(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// First PUT creates the Secret with just the credential.
	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "token-v1"},
	}
	status, _ := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusNoContent {
		t.Fatalf("first PUT failed: %d", status)
	}

	// Simulate an admin adding an extra field via kubectl.
	secret, _ := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	secret.StringData["admin-note"] = "pinned-to-v2.0"
	k.Typed.CoreV1().Secrets("gameplane-games").Update(context.Background(), secret, metav1.UpdateOptions{})

	// Second PUT rotates the credential without nuking the admin field.
	body2 := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "token-v2"},
	}
	status, _ = doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body2)
	if status != http.StatusNoContent {
		t.Fatalf("rotation PUT failed: %d", status)
	}

	// Verify both the new token and the admin field are present.
	secret, _ = k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if secret.StringData["token"] != "token-v2" {
		t.Fatalf("rotated token = %q, want token-v2", secret.StringData["token"])
	}
	if secret.StringData["admin-note"] != "pinned-to-v2.0" {
		t.Fatalf("admin field was lost during rotation")
	}
}

func TestTunnelCreds_GetNotConfigured(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	status, respBody := doTunnelReq(t, router, "GET", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", status)
	}

	checkTunnelStatus(t, respBody, false, true, false)
}

func TestTunnelCreds_GetConfigured(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// First PUT to configure
	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "my-token"},
	}
	doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)

	// The fake typed client doesn't convert StringData to Data automatically.
	// Manually sync them to match what production Kubernetes would do.
	syncSecretData(t, k, "gameplane-games", "test-server-tunnel-auth")

	// Now GET should report configured
	status, respBody := doTunnelReq(t, router, "GET", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", status)
	}

	checkTunnelStatus(t, respBody, true, true, true)
}

func TestTunnelCreds_GetNeverLeaksValue(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// PUT a credential
	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "super-secret-token-12345"},
	}
	doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)

	// The fake typed client doesn't convert StringData to Data automatically.
	// Manually sync them to match what production Kubernetes would do.
	syncSecretData(t, k, "gameplane-games", "test-server-tunnel-auth")

	// GET and verify response never contains the value
	_, respBody := doTunnelReq(t, router, "GET", "/servers/test-server:tunnel-credentials", nil)
	if bytes.Contains(respBody, []byte("super-secret-token-12345")) {
		t.Fatal("GET response contains the credential value")
	}
}

func TestTunnelCreds_Delete(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// PUT to configure
	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "my-token"},
	}
	doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)

	// Verify configured
	secret, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret before delete: %v", err)
	}
	if secret == nil {
		t.Fatal("secret should exist before delete")
	}

	// DELETE
	status, _ := doTunnelReq(t, router, "DELETE", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", status)
	}

	// Verify Secret was deleted
	_, err = k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if err == nil {
		t.Fatal("secret should be deleted after DELETE")
	}

	// Verify GameServer credentialsSecretRef was cleared
	updated, err := k.Dynamic.Resource(kube.GVRs["servers"]).
		Namespace("gameplane-games").
		Get(context.Background(), "test-server", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated server: %v", err)
	}
	secretRef, _, _ := getNestedString(updated.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if secretRef != "" {
		t.Fatalf("credentialsSecretRef should be cleared, got %q", secretRef)
	}
}

func TestTunnelCreds_DeleteNotConfigured(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// DELETE on an unconfigured server should not error
	status, _ := doTunnelReq(t, router, "DELETE", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", status)
	}
}

// TestTunnelCreds_DeleteRefusedWhenTunnelEnabled verifies that DELETE is
// rejected if the tunnel is currently enabled, and that the Secret still exists.
func TestTunnelCreds_DeleteRefusedWhenTunnelEnabled(t *testing.T) {
	k := savedTunnelFixture(t, true)

	router := newTunnelCredsRouter(t, k)

	// Attempt DELETE
	status, respBody := doTunnelReq(t, router, "DELETE", "/servers/test-server:tunnel-credentials", nil)

	// Should be rejected with Conflict (409).
	if status != http.StatusConflict {
		t.Fatalf("DELETE with tunnel enabled should return 409, got %d", status)
	}

	// Error message should mention disabling the tunnel.
	if !bytes.Contains(respBody, []byte("disable the tunnel")) {
		t.Fatalf("error message should mention disabling the tunnel, got: %s", respBody)
	}

	// Verify the Secret still exists.
	_, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Secret should still exist after rejected DELETE, but got error: %v", err)
	}

	// Verify the credentialsSecretRef is still set on the GameServer.
	updated, _ := k.Dynamic.Resource(kube.GVRs["servers"]).
		Namespace("gameplane-games").
		Get(context.Background(), "test-server", metav1.GetOptions{})
	secretRef, _, _ := getNestedString(updated.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if secretRef != "test-server-tunnel-auth" {
		t.Fatalf("credentialsSecretRef should remain set after rejected DELETE")
	}
}

// TestTunnelCreds_DeleteSucceedsWhenTunnelDisabled verifies that DELETE works
// when the tunnel is disabled: the Secret is deleted and the credentialsSecretRef
// is cleared from the GameServer.
func TestTunnelCreds_DeleteSucceedsWhenTunnelDisabled(t *testing.T) {
	k := savedTunnelFixture(t, false)

	router := newTunnelCredsRouter(t, k)

	// DELETE should succeed (204).
	status, _ := doTunnelReq(t, router, "DELETE", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusNoContent {
		t.Fatalf("DELETE with tunnel disabled should succeed, got %d", status)
	}

	// Verify the Secret was deleted.
	_, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "test-server-tunnel-auth", metav1.GetOptions{})
	if err == nil {
		t.Fatalf("Secret should be deleted after successful DELETE")
	}

	// Verify the credentialsSecretRef was cleared from the GameServer.
	updated, _ := k.Dynamic.Resource(kube.GVRs["servers"]).
		Namespace("gameplane-games").
		Get(context.Background(), "test-server", metav1.GetOptions{})
	secretRef, _, _ := getNestedString(updated.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if secretRef != "" {
		t.Fatalf("credentialsSecretRef should be cleared after successful DELETE, got %q", secretRef)
	}
}

func TestTunnelCreds_BadJSON(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	req := httptest.NewRequestWithContext(context.Background(), "PUT", "/servers/test-server:tunnel-credentials", bytes.NewReader([]byte("{not json")))
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON should be rejected, got %d", rr.Code)
	}
}

func TestTunnelCreds_GetMissingSecret(t *testing.T) {
	gs := tunnelWithReference(t, "missing-secret", false)
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	status, respBody := doTunnelReq(t, router, "GET", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", status)
	}

	checkTunnelStatus(t, respBody, false, false, false)
}

func TestTunnelCreds_Put_ExistingUnownedSecretConflict(t *testing.T) {
	gs := newGameServer("gameplane-games", "test-server")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// Create an unowned secret with the canonical name
	unownedSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-server-tunnel-auth",
			Namespace: "gameplane-games",
			// No OwnerReferences
		},
		Data: map[string][]byte{"token": []byte("initial")},
	}
	if _, err := k.Typed.CoreV1().Secrets("gameplane-games").Create(context.Background(), unownedSecret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create unowned secret: %v", err)
	}

	body := putReq{
		Provider: "frp",
		Values:   map[string]string{"token": "new-token"},
	}
	status, _ := doTunnelReq(t, router, "PUT", "/servers/test-server:tunnel-credentials", body)
	if status != http.StatusConflict {
		t.Fatalf("PUT on unowned secret status = %d, want 409 Conflict", status)
	}
}

func TestTunnelCreds_Delete_UnownedSecretForbidden(t *testing.T) {
	gs := tunnelWithReference(t, "foreign-secret", false)
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)

	// Create a secret NOT owned by test-server (e.g. backup or another server)
	foreignSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foreign-secret",
			Namespace: "gameplane-games",
			// No OwnerReferences to test-server
		},
		Data: map[string][]byte{"password": []byte("secret-pass")},
	}
	if _, err := k.Typed.CoreV1().Secrets("gameplane-games").Create(context.Background(), foreignSecret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create foreign secret: %v", err)
	}

	status, _ := doTunnelReq(t, router, "DELETE", "/servers/test-server:tunnel-credentials", nil)
	if status != http.StatusForbidden {
		t.Fatalf("DELETE referencing unowned secret status = %d, want 403 Forbidden", status)
	}

	// Verify foreign secret was NOT deleted
	sec, err := k.Typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "foreign-secret", metav1.GetOptions{})
	if err != nil || sec == nil {
		t.Fatal("foreign secret was deleted! Must be preserved.")
	}
}

func TestTunnelCreds_ProviderSwitchLeavesOnlyNewProviderKey(t *testing.T) {
	const ns, name, secretName = "gameplane-games", "test-server", "test-server-tunnel-auth"
	const serverPath = "/servers/" + name
	const path = serverPath + ":tunnel-credentials"
	gs := newGameServer(ns, name)
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)
	secrets := k.Typed.CoreV1().Secrets(ns)
	expect := func(method, url string, body any, want int) []byte {
		t.Helper()
		status, raw := doTunnelReq(t, router, method, url, body)
		if status != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, url, status, want, raw)
		}
		return raw
	}
	switchProvider := func(want int) {
		t.Helper()
		var current map[string]any
		if err := json.Unmarshal(expect(http.MethodGet, serverPath, nil, http.StatusOK), &current); err != nil {
			t.Fatal(err)
		}
		if err := unstructured.SetNestedField(current, "tailscale", "spec", "networking", "tunnel", "provider"); err != nil {
			t.Fatal(err)
		}
		expect(http.MethodPut, serverPath, current, want)
	}
	checkSecret := func(key, value string) {
		t.Helper()
		secret, err := secrets.Get(t.Context(), secretName, metav1.GetOptions{})
		if err != nil || !validTunnelSecret(secret, gs, secretName) || len(secret.Data) != 1 || string(secret.Data[key]) != value ||
			len(secret.StringData) != 1 || secret.StringData[key] != value {
			t.Fatalf("expected only %s on the owned Secret: %v", key, err)
		}
	}
	frp := putReq{Provider: "frp", Values: map[string]string{"token": "frp-token"}}
	ts := putReq{Provider: "tailscale", Values: map[string]string{"authKey": "ts-key"}}
	expect(http.MethodPut, path, frp, http.StatusNoContent)
	syncSecretData(t, k, ns, secretName)

	// Even a disabled tunnel must unlink its old credentials before the
	// recipient can change. Neither rejected request may alter the FRP key.
	expect(http.MethodPut, path, ts, http.StatusForbidden)
	switchProvider(http.StatusForbidden)
	checkSecret("token", "frp-token")
	expect(http.MethodDelete, path, nil, http.StatusNoContent)
	if _, err := secrets.Get(t.Context(), secretName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected the FRP Secret to be deleted, got %v", err)
	}
	checkTunnelStatus(t, expect(http.MethodGet, path, nil, http.StatusOK), false, true, false)
	expect(http.MethodPut, path, ts, http.StatusForbidden)
	switchProvider(http.StatusOK)
	expect(http.MethodPut, path, ts, http.StatusNoContent)
	syncSecretData(t, k, ns, secretName)
	checkSecret("authKey", "ts-key")
	checkStableTunnelStatus(t, router, path, true, true, true)
}

// A legacy unlinked Secret may hold multiple provider keys and unrelated data.
func TestTunnelCreds_LegacySecretRotationPreservesUnrelatedData(t *testing.T) {
	const ns, name, secretName = "gameplane-games", "test-server", "test-server-tunnel-auth"
	gs := newGameServer(ns, name)
	if err := unstructured.SetNestedMap(gs.Object, map[string]any{"provider": "tailscale", "enabled": false}, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(t, k)
	path := "/servers/" + name + ":tunnel-credentials"
	old := ownedTunnelAuthSecret(ns, name, string(gs.GetUID()), map[string]string{
		"token": "frp-token", "secretKey": "playit-key", "authKey": "old-ts", "admin-note": "keep-me",
	})
	old.StringData = map[string]string{"token": "frp-token", "secretKey": "playit-key"}
	if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), old, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, respBody := doTunnelReq(t, router, "PUT", path, putReq{
		Provider: "tailscale",
		Values:   map[string]string{"authKey": "ts-key"},
	})
	if status != http.StatusNoContent {
		t.Fatalf("tailscale PUT status = %d, want 204; body=%s", status, respBody)
	}
	syncSecretData(t, k, ns, secretName)

	secret, err := k.Typed.CoreV1().Secrets(ns).Get(context.Background(), secretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret after switch: %v", err)
	}
	for _, key := range []string{"token", "secretKey"} {
		if _, ok := secret.Data[key]; ok {
			t.Fatalf("previous provider key %s still in data after the switch", key)
		}
		if _, ok := secret.StringData[key]; ok {
			t.Fatalf("previous provider key %s still in stringData after the switch", key)
		}
	}
	if got := string(secret.Data["authKey"]); got != "ts-key" {
		t.Fatalf("authKey = %q, want ts-key", got)
	}
	if got := string(secret.Data["admin-note"]); got != "keep-me" {
		t.Fatalf("admin-note = %q, want keep-me (non-provider keys must be kept)", got)
	}

	checkStableTunnelStatus(t, router, path, true, true, true)
}

func TestTunnelCreds_RefusesDifferentProviderWhileEnabled(t *testing.T) {
	const ns, name, secretName = "gameplane-games", "test-server", "test-server-tunnel-auth"
	k := savedTunnelFixture(t, true)
	router := newTunnelCredsRouter(t, k)
	path := "/servers/" + name + ":tunnel-credentials"
	status, respBody := doTunnelReq(t, router, "PUT", path, putReq{
		Provider: "tailscale",
		Values:   map[string]string{"authKey": "ts-key"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("tailscale PUT status = %d, want 403; body=%s", status, respBody)
	}
	secret, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), secretName, metav1.GetOptions{})
	if err != nil || string(secret.Data["token"]) != "my-token" || len(secret.Data) != 1 || len(secret.StringData) != 0 {
		t.Fatalf("credential for the active provider changed: %v", err)
	}
}

func TestTunnelCreds_GetUsesSavedProviderOnly(t *testing.T) {
	const path = "/servers/test-server:tunnel-credentials"
	for _, tc := range []struct{ name, provider, key string }{
		{"frp", "frp", "token"},
		{"tailscale", "tailscale", "authKey"},
		{"playit", "playit", "secretKey"},
		{"missing", "", ""},
		{"empty", "", ""},
		{"unknown", "unknown", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs := tunnelWithReference(t, "test-server-tunnel-auth", false)
			if tc.name == "missing" {
				unstructured.RemoveNestedField(gs.Object, "spec", "networking", "tunnel", "provider")
			} else if err := unstructured.SetNestedField(gs.Object, tc.provider, "spec", "networking", "tunnel", "provider"); err != nil {
				t.Fatal(err)
			}
			k := fakeKubeClient(gs)
			secret := ownedTunnelAuthSecret(gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), map[string]string{
				"token": "a", "authKey": "b", "secretKey": "c",
			})
			secrets := k.Typed.CoreV1().Secrets(gs.GetNamespace())
			saved, err := secrets.Create(t.Context(), secret, metav1.CreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			router := newTunnelCredsRouter(t, k)
			checkStableTunnelStatus(t, router, path, tc.key != "", tc.key != "", true)
			if tc.key == "" {
				return
			}
			// Status is redacted. Remove only the saved provider's key and
			// prove neither remaining credential is used as a fallback.
			delete(saved.Data, tc.key)
			if _, err := secrets.Update(t.Context(), saved, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			checkStableTunnelStatus(t, router, path, false, true, true)
		})
	}
}

// Cleanup must cover every provider in the credential catalog.
func TestTunnelProviderOrder_CoversEveryProvider(t *testing.T) {
	if len(tunnelProviderOrder) != len(tunnelProviderKeys) {
		t.Fatalf("tunnelProviderOrder has %d providers, tunnelProviderKeys has %d", len(tunnelProviderOrder), len(tunnelProviderKeys))
	}
	seen := make(map[string]bool)
	for _, p := range tunnelProviderOrder {
		if seen[p] {
			t.Fatalf("tunnelProviderOrder repeats %q", p)
		}
		seen[p] = true
		if _, ok := tunnelProviderKeys[p]; !ok {
			t.Fatalf("tunnelProviderOrder lists %q, which has no credential keys", p)
		}
	}
}
