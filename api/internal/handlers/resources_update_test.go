package handlers

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func templateObj(name string, labels map[string]string) *unstructured.Unstructured {
	o := newServerObj("", name)
	o.Object["apiVersion"] = "gameplane.local/v1alpha1"
	o.Object["kind"] = "GameTemplate"
	delete(o.Object["metadata"].(map[string]any), "namespace")
	if labels != nil {
		o.SetLabels(labels)
	}
	return o
}

// gameServerWithTunnel builds a GameServer with spec.networking.tunnel set,
// its UID fixed so a Secret's ownerReference can be pinned to match it.
func gameServerWithTunnel(ns, name, uid, provider string) *unstructured.Unstructured {
	o := newServerObj(ns, name)
	o.SetUID(types.UID(uid))
	o.SetResourceVersion("1")
	o.Object["spec"].(map[string]any)["networking"] = map[string]any{
		"expose": "ClusterIP",
		"tunnel": map[string]any{"enabled": true, "provider": provider},
	}
	return o
}

// ownedTunnelAuthSecret builds a <server>-tunnel-auth Secret owned by the
// named GameServer (matching isServerOwnedSecretObject), pre-populated with
// data (as if StringData had already been synced to Data, as the real API
// server does).
func ownedTunnelAuthSecret(ns, serverName, uid string, data map[string]string) *corev1.Secret {
	byteData := make(map[string][]byte, len(data))
	for k, v := range data {
		byteData[k] = []byte(v)
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            serverName + "-tunnel-auth",
			Namespace:       ns,
			UID:             types.UID("secret-" + serverName),
			ResourceVersion: "4",
			OwnerReferences: []metav1.OwnerReference{
				{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: serverName, UID: types.UID(uid)},
			},
		},
		Data: byteData,
	}
}

// updateHandler's success paths (namespaced + cluster) and its own decode
// error path are distinct from createHandler's; the existing fake tests
// only reach the managed-template block. Cover the rest here.

func TestResources_Update_NamespacedSuccess(t *testing.T) {
	k := fakeKubeClient(newServerObj("gameplane-games", "alpha"))
	r := adminWorkloadRoutes(t, k)
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": "alpha", "namespace": "gameplane-games", "resourceVersion": "1"},
		"spec":       map[string]any{"templateRef": map[string]any{"name": "minecraft"}, "suspended": true},
	}
	rr := do(t, r, "PUT", "/servers/alpha", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("put namespaced: got %d %s, want 200", rr.Code, rr.Body)
	}
}

func TestResources_Update_ClusterUnmanagedSuccess(t *testing.T) {
	k := fakeKubeClient(templateObj("minecraft", nil)) // no managed-by label
	r := adminWorkloadRoutes(t, k)
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": "minecraft"},
		"spec":       map[string]any{"image": "y", "game": "minecraft", "version": "2"},
	}
	rr := doWithUser(t, r, "PUT", "/templates/minecraft", body, testAdminUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("put cluster unmanaged: got %d %s, want 200", rr.Code, rr.Body)
	}
}

func TestResources_Update_BadJSON(t *testing.T) {
	k := fakeKubeClient(newServerObj("gameplane-games", "alpha"))
	r := adminWorkloadRoutes(t, k)
	rr := doRaw(t, r, "PUT", "/servers/alpha", "not json")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("put bad json: got %d, want 400", rr.Code)
	}
}

// A managed template missing the module-name label falls back to the
// template name in the conflict message.
func TestResources_ManagedTemplate_ModNameFallback(t *testing.T) {
	k := fakeKubeClient(templateObj("minecraft", map[string]string{"gameplane.local/managed-by": "Module"}))
	r := adminWorkloadRoutes(t, k)
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": "minecraft"},
		"spec":       map[string]any{"image": "x"},
	}
	rr := do(t, r, "PUT", "/templates/minecraft", body)
	if rr.Code != http.StatusConflict {
		t.Fatalf("put managed (no module-name): got %d %s, want 409", rr.Code, rr.Body)
	}
	if !strings.Contains(rr.Body.String(), "minecraft") {
		t.Fatalf("conflict message should name the template: %s", rr.Body.String())
	}
}

// Exercise the generic PUT with the current revision and the same write-only
// reference omission as a client. Check storage, not just the projected reply.
func tunnelPUT(t *testing.T, k *kube.Client, gs *unstructured.Unstructured) func(map[string]any, int) {
	t.Helper()
	r := adminWorkloadRoutes(t, k)
	ns, name := gs.GetNamespace(), gs.GetName()
	read := func() (*unstructured.Unstructured, *corev1.Secret) {
		t.Helper()
		server, err := k.GetServer(t.Context(), ns, name)
		if err != nil {
			t.Fatal(err)
		}
		secret, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), name+"-tunnel-auth", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return server, nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return server, secret
	}
	return func(tunnel map[string]any, want int) {
		t.Helper()
		before, priorSecret := read()
		body := before.DeepCopy()
		if tunnel == nil {
			unstructured.RemoveNestedField(body.Object, "spec", "networking", "tunnel")
		} else if err := unstructured.SetNestedMap(body.Object, tunnel, "spec", "networking", "tunnel"); err != nil {
			t.Fatal(err)
		}
		unstructured.RemoveNestedField(body.Object, "spec", "networking", "tunnel", "credentialsSecretRef")
		rr := do(t, r, http.MethodPut, "/servers/"+name, body)
		if rr.Code != want {
			t.Fatalf("PUT tunnel %v: got %d %s, want %d", tunnel, rr.Code, rr.Body, want)
		}
		after, secret := read()
		if want == http.StatusForbidden {
			if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(priorSecret, secret) {
				t.Fatal("refused tunnel update changed the GameServer or its Secret")
			}
			return
		}
		saved, found, err := unstructured.NestedMap(after.Object, "spec", "networking", "tunnel")
		if err != nil || found != (tunnel != nil) || !reflect.DeepEqual(saved, tunnel) {
			t.Fatalf("stored tunnel = %v, want %v: %v", saved, tunnel, err)
		}
		if tunnel == nil || tunnel["provider"] == strAt(before, "spec", "networking", "tunnel", "provider") {
			if !reflect.DeepEqual(priorSecret, secret) {
				t.Fatal("disabling or removing a tunnel changed its Secret")
			}
		}
	}
}

// Legacy tunnels can be enabled without a link. Shutdown must commit before
// changing providers, and a detached credential cannot enable the new one.
func switchUnlinkedTunnel(t *testing.T, k *kube.Client, gs *unstructured.Unstructured) {
	t.Helper()
	put := tunnelPUT(t, k, gs)
	on := map[string]any{"enabled": true, "provider": "tailscale"}
	off := map[string]any{"enabled": false, "provider": "tailscale"}
	put(on, http.StatusForbidden)
	put(off, http.StatusForbidden)
	put(map[string]any{"enabled": false, "provider": "frp"}, http.StatusOK)
	put(on, http.StatusForbidden)
	put(off, http.StatusOK)
	put(on, http.StatusForbidden)
}

func TestResources_Update_DisabledLinkedTunnel_BlocksSwitchAndRemoval(t *testing.T) {
	const ref = "test-server-tunnel-auth"
	gs := tunnelWithReference(t, ref, true)
	k := fakeKubeClient(gs, redactTemplate(), ownedServerInput("Secret", ref, gs))
	secret := ownedTunnelAuthSecret(gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), map[string]string{"token": "frp-token"})
	if _, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	put := tunnelPUT(t, k, gs)
	disabled := disabledFRP()
	disabled["credentialsSecretRef"] = map[string]any{"name": ref}
	put(disabled, http.StatusOK)
	disabled["provider"] = "tailscale"
	put(disabled, http.StatusForbidden)
	put(nil, http.StatusForbidden)
}

// A provider switch must prune the superseded key from a legacy
// multi-provider Secret once the spec write succeeds.
func TestResources_Update_TunnelProviderSwitch_PrunesStaleCredential(t *testing.T) {
	const ns, name, uid = "gameplane-games", "alpha", "test-uid-1"
	gs := gameServerWithTunnel(ns, name, uid, "frp")
	secret := ownedTunnelAuthSecret(ns, name, uid, map[string]string{
		"token": "frp-token", "secretKey": "playit-key", "authKey": "ts-key", "other": "preserve",
	})
	k := fakeKubeClient(gs, redactTemplate())
	if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret: %v", err)
	}
	switchUnlinkedTunnel(t, k, gs)

	got, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), name+"-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	for _, key := range []string{"token", "secretKey"} {
		if _, ok := got.Data[key]; ok {
			t.Fatalf("obsolete key %q still present after provider switch", key)
		}
	}
	if string(got.Data["authKey"]) != "ts-key" {
		t.Fatal("provider switch changed the destination authKey")
	}
	if string(got.Data["other"]) != "preserve" {
		t.Fatal("provider switch changed unrelated Secret data")
	}
}

// An update that leaves spec.networking.tunnel.provider unchanged must not
// touch the tunnel-auth Secret at all.
func TestResources_Update_TunnelProviderUnchanged_LeavesSecretAlone(t *testing.T) {
	const ns, name, uid = "gameplane-games", "beta", "test-uid-2"
	gs := gameServerWithTunnel(ns, name, uid, "frp")
	secret := ownedTunnelAuthSecret(ns, name, uid, map[string]string{"token": "frp-token"})
	k := fakeKubeClient(gs, redactTemplate())
	if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret: %v", err)
	}
	r := adminWorkloadRoutes(t, k)

	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": ns, "uid": uid, "resourceVersion": "1"},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
			"suspended":   true,
			"networking": map[string]any{
				"expose": "ClusterIP",
				"tunnel": map[string]any{"enabled": true, "provider": "frp"},
			},
		},
	}
	rr := do(t, r, "PUT", "/servers/"+name, body)
	if rr.Code != http.StatusOK {
		t.Fatalf("put: got %d %s, want 200", rr.Code, rr.Body)
	}

	got, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), name+"-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if string(got.Data["token"]) != "frp-token" {
		t.Fatalf("token = %q, want frp-token (unchanged provider must not touch the secret)", got.Data["token"])
	}
}

// Removing a disabled, unlinked tunnel leaves its detached credential intact.
func TestResources_Update_TunnelRemoved_KeepsStoredCredential(t *testing.T) {
	const ns, name, uid = "gameplane-games", "delta", "test-uid-4"
	gs := gameServerWithTunnel(ns, name, uid, "frp")
	secret := ownedTunnelAuthSecret(ns, name, uid, map[string]string{"token": "frp-token"})
	k := fakeKubeClient(gs, redactTemplate())
	if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret: %v", err)
	}
	put := tunnelPUT(t, k, gs)
	put(nil, http.StatusForbidden)
	put(map[string]any{"enabled": false, "provider": "frp"}, http.StatusOK)
	put(nil, http.StatusOK)

	got, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), name+"-tunnel-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if string(got.Data["token"]) != "frp-token" {
		t.Fatalf("token = %q, want frp-token (removing the tunnel must not delete the stored credential)", got.Data["token"])
	}
}

// A provider switch on a GameServer with no tunnel-auth Secret yet (or one
// already deleted) must not fail the spec update.
func TestResources_Update_TunnelProviderSwitch_MissingSecretNotAnError(t *testing.T) {
	const ns, name, uid = "gameplane-games", "gamma", "test-uid-3"
	gs := gameServerWithTunnel(ns, name, uid, "frp")
	k := fakeKubeClient(gs, redactTemplate()) // no tunnel-auth secret seeded
	switchUnlinkedTunnel(t, k, gs)
	if _, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), name+"-tunnel-auth", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("prune path must leave the Secret absent, got %v", err)
	}
}

// spec.origin marks a Backup as generated by a BackupSchedule, and retention
// prunes by it (#960). A Backup created through the panel is always manual,
// so a client-supplied origin must never reach the cluster.
func TestResources_Create_BackupDropsOrigin(t *testing.T) {
	k := fakeKubeClient()
	r := recoveryTestRouter(t, k)
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "Backup",
		"metadata":   map[string]any{"name": "manual-1"},
		"spec": map[string]any{
			"strategy":  "volume-snapshot",
			"serverRef": map[string]any{"name": "alpha"},
			"origin":    map[string]any{"scheduleName": "alpha-auto", "scheduleUID": "u1", "serverUID": "u2"},
		},
	}
	rr := do(t, r, "POST", "/backups", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create backup: got %d %s, want 201", rr.Code, rr.Body)
	}
	got, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace("gameplane-games").
		Get(context.Background(), "manual-1", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created backup: %v", err)
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(got.Object, "spec", "origin"); found {
		t.Error("spec.origin reached the cluster, want it dropped")
	}
	if name, _, _ := unstructured.NestedString(got.Object, "spec", "serverRef", "name"); name != "alpha" {
		t.Errorf("spec.serverRef.name = %q, want the rest of the spec kept", name)
	}
}
