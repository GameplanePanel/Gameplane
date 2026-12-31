package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// validateTunnelValues checks that the provided values map contains exactly
// the expected keys for the provider, and that all values are non-empty.
func validateTunnelValues(values map[string]string, expectedKeys []string) error {
	if len(values) != len(expectedKeys) {
		return fmt.Errorf("expected %d key(s) for provider, got %d", len(expectedKeys), len(values))
	}

	seen := make(map[string]bool)
	for key, val := range values {
		seen[key] = true
		if val == "" || val == configRedactedMarker {
			return fmt.Errorf("empty value for key: %s", key)
		}
	}

	for _, expected := range expectedKeys {
		if !seen[expected] {
			return fmt.Errorf("missing required key: %s", expected)
		}
	}

	return nil
}

// tunnelCredentialPatch clears inactive provider keys from both data maps.
// Keep the active provider and any unrelated keys during a rotation. Callers
// must first establish removal authority.
func tunnelCredentialPatch(provider string, values map[string]string) map[string]any {
	stringData := make(map[string]any, len(values))
	for key, val := range values {
		stringData[key] = val
	}
	data := map[string]any{}
	for _, other := range tunnelProviderOrder {
		if other == provider {
			continue
		}
		for _, key := range tunnelProviderKeys[other] {
			if _, keep := values[key]; keep {
				continue
			}
			data[key] = nil
			stringData[key] = nil
		}
	}
	patch := map[string]any{"stringData": stringData}
	if len(data) > 0 {
		patch["data"] = data
	}
	return patch
}

// pruneStaleTunnelProviderKeys cleans up older multi-provider Secrets after
// a spec change. It leaves an absent or foreign Secret untouched.
func pruneStaleTunnelProviderKeys(ctx context.Context, k *kube.Client, ns, serverName string, gsUID types.UID, newProvider string) error {
	prior, bound := access.ServerFrom(ctx)
	rt := access.RuntimeFrom(ctx)
	if !bound || !accessRuntimeReady(rt) || prior.Revalidate == nil || !mayRemoveTunnelCredential(ctx) ||
		!sameServerResult(prior.Server.Object, ns, serverName, string(gsUID)) || len(tunnelProviderKeys[newProvider]) == 0 {
		return nil
	}
	secretName := serverName + "-tunnel-auth"
	// The generic PUT changed the provider. Check the committed provider and
	// its purpose before reading a Secret and again immediately before mutation.
	authorized := func() (*unstructured.Unstructured, bool) {
		cl := prior.Server.Target.Cluster
		current, ok := currentServerDetail(ctx, prior, cl, ns, serverName)
		client, registered := rt.Registry.Get(cl)
		gs := current.Server.Object
		return gs, ok && registered && client == k && workloadClientReady(k) && sameServerResult(gs, ns, serverName, string(gsUID)) &&
			strAt(gs, "spec", "networking", "tunnel", "provider") == newProvider &&
			tunnelKeyAvailable(ctx, current, secretName) && tunnelAllowed(ctx, current, http.MethodDelete)
	}
	gs, ok := authorized()
	if !ok {
		return nil
	}
	existing, err := k.Typed.CoreV1().Secrets(ns).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get tunnel-auth secret %s/%s: %w", ns, secretName, err)
	}
	if !validTunnelSecret(existing, gs, secretName) || existing.Immutable != nil && *existing.Immutable {
		return nil
	}
	if _, ok := authorized(); !ok {
		return nil
	}

	patch := tunnelCredentialPatch(newProvider, nil)
	if data, _ := patch["data"].(map[string]any); len(data) == 0 {
		// Nothing stale to remove.
		return nil
	}
	patchBytes, err := json.Marshal(conditionObjectPatch(patch, existing))
	if err != nil {
		return fmt.Errorf("marshal tunnel-auth prune patch: %w", err)
	}
	if _, err := k.Typed.CoreV1().Secrets(ns).Patch(
		ctx, secretName, types.MergePatchType, patchBytes, metav1.PatchOptions{},
	); err != nil {
		return fmt.Errorf("patch tunnel-auth secret %s/%s: %w", ns, secretName, err)
	}
	return nil
}

func getNestedString(obj map[string]any, path ...string) (string, bool, error) {
	return unstructured.NestedString(obj, path...)
}

// Replacement and removal have independent permissions. Obsolete credentials
// survive a provider switch or key rotation if removal is unavailable.
func mayRemoveTunnelCredential(ctx context.Context) bool {
	b, ok := access.ServerFrom(ctx)
	return ok && accessRuntimeReady(access.RuntimeFrom(ctx)) && tunnelAllowed(ctx, b, http.MethodDelete)
}

func isServerOwnedSecretObject(sec *corev1.Secret, serverName string, gsUID types.UID) bool {
	return sec != nil && !sa.HasRCONGrant(sec.Annotations) && !serviceCredential(sec.Name, string(sec.Type), sec.Labels) && soleServerOwner(sec, serverName, gsUID)
}

// Kubernetes writes and deletes must be conditional on both Secret identity
// and version. A partial response would silently drop those preconditions.
func validTunnelSecret(sec *corev1.Secret, gs *unstructured.Unstructured, name string) bool {
	return sec != nil && sec.Name == name && sec.Namespace == gs.GetNamespace() && sec.UID != "" && sec.ResourceVersion != "" &&
		isServerOwnedSecretObject(sec, gs.GetName(), gs.GetUID())
}
