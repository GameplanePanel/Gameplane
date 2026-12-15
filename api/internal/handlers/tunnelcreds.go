package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Provider key names as documented in docs/tunnels.md.
var tunnelProviderKeys = map[string][]string{
	"frp":       {"token"},
	"tailscale": {"authKey"},
	"playit":    {"secretKey"},
}

// tunnelProviderOrder fixes the order in which providers are matched
// against a Secret's keys, so reads never depend on map iteration order.
// It must list every key of tunnelProviderKeys.
var tunnelProviderOrder = []string{"frp", "tailscale", "playit"}

// MountTunnelCredentials wires tunnel credential management endpoints.
// The server access middleware checks the redacted view and the dedicated
// replace or remove permission on the selected server.
func MountTunnelCredentials(r chi.Router, reg *kube.Registry) {
	h := &tunnelCredsHandler{reg: reg}
	r.Put("/servers/{name}:tunnel-credentials", h.put)
	r.Get("/servers/{name}:tunnel-credentials", h.get)
	r.Delete("/servers/{name}:tunnel-credentials", h.delete)
}

type tunnelCredsHandler struct {
	reg *kube.Registry
}

func tunnelServer(w http.ResponseWriter, req *http.Request, k *kube.Client, ns, name string) (*unstructured.Unstructured, bool) {
	if _, bound := access.ServerFrom(req.Context()); !bound && access.RuntimeFrom(req.Context()) != nil {
		http.NotFound(w, req)
		return nil, false
	}
	obj, ok := authorizedServer(w, req, k, ns, name)
	if !ok {
		return nil, false
	}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		http.Error(w, "invalid credential identity", http.StatusBadRequest)
		return nil, false
	}
	if obj.GetUID() == "" || obj.GetDeletionTimestamp() != nil ||
		query.Has("expectedUid") && (len(query["expectedUid"]) != 1 || query.Get("expectedUid") != string(obj.GetUID())) {
		http.NotFound(w, req)
		return nil, false
	}
	if rv := query.Get("resourceVersion"); query.Has("resourceVersion") && (len(query["resourceVersion"]) != 1 || rv == "" || rv != obj.GetResourceVersion()) {
		http.Error(w, "server changed; refresh the settings", http.StatusConflict)
		return nil, false
	}
	return obj, true
}

// putReq is the request body for PUT /servers/{name}:tunnel-credentials.
type putReq struct {
	Provider string            `json:"provider"`
	Values   map[string]string `json:"values"`
}

// getResp is the response body for GET /servers/{name}:tunnel-credentials.
type getResp struct {
	Configured bool     `json:"configured"`
	SecretName string   `json:"secretName"`
	Keys       []string `json:"keys"`
}

// put creates or updates a tunnel credential Secret and patches the GameServer
// to reference it. The Secret is named <server>-tunnel-auth and is owned by
// the GameServer so it is garbage-collected when the server is deleted.
func (h *tunnelCredsHandler) put(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveCluster(w, req, h.reg)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}

	var body putReq
	if !strictJSONBody(w, req, &body, 1<<16) {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.invalid_request_body", nil))
		return
	}

	// Validate provider is known.
	expectedKeys, ok := tunnelProviderKeys[body.Provider]
	if !ok {
		httperr.WriteCode(w, req, http.StatusBadRequest, fmt.Errorf("unknown provider: %s", body.Provider))
		return
	}

	// Validate values match provider's expected keys.
	if err := validateTunnelValues(body.Values, expectedKeys); err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return
	}

	// Check the authorized GameServer before accessing its credentials.
	gs, ok := tunnelServer(w, req, k, ns, name)
	if !ok {
		return
	}

	// Create or update the Secret with the credential values.
	secretName := name + "-tunnel-auth"
	if !tunnelMatchesRecipient(req.Context(), gs, body.Provider) || !tunnelKeyAvailable(req.Context(), k, gs) || !tunnelActionCurrent(req.Context(), k, gs, false) {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: ns,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "gameplane.local/v1alpha1",
					Kind:       "GameServer",
					Name:       name,
					UID:        gs.GetUID(),
				},
			},
		},
		StringData: body.Values,
	}

	// Try create first; on AlreadyExists, fall through to a JSON-merge patch.
	// This preserves any extra fields an admin may have set via kubectl and
	// pins updates to the Secret whose ownership was checked below.
	_, err := k.Typed.CoreV1().Secrets(ns).Create(req.Context(), desired, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		httperr.Write(w, req, err)
		return
	}
	if err != nil {
		// Secret already exists; verify ownership before patching to prevent
		// modifying Secrets not owned by this server.
		existing, getErr := k.Typed.CoreV1().Secrets(ns).Get(req.Context(), secretName, metav1.GetOptions{})
		if getErr != nil {
			httperr.Write(w, req, getErr)
			return
		}
		if !isServerOwnedSecretObject(existing, name, gs.GetUID()) || existing.Immutable != nil && *existing.Immutable || !tunnelActionCurrent(req.Context(), k, gs, false) {
			httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_conflict", nil))
			return
		}

		// Preserve unrelated fields and keep inactive keys unless the editor
		// also has removal authority.
		activeProvider, _, apErr := getNestedString(gs.Object, "spec", "networking", "tunnel", "provider")
		if apErr != nil {
			httperr.Write(w, req, apErr)
			return
		}
		patch := map[string]any{"stringData": body.Values}
		if mayRemoveTunnelCredential(req.Context()) && tunnelActionCurrent(req.Context(), k, gs, true) {
			patch = tunnelCredentialPatch(body.Provider, activeProvider, body.Values)
		}
		patchBytes, mErr := json.Marshal(conditionObjectPatch(patch, existing))
		if mErr != nil {
			httperr.Write(w, req, mErr)
			return
		}
		_, err = k.Typed.CoreV1().Secrets(ns).Patch(
			req.Context(), secretName, types.MergePatchType, patchBytes, metav1.PatchOptions{},
		)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
	}

	// A rotation already has the correct reference. Linking a new Secret is
	// another dispatch after the call to Kubernetes. Recheck it independently.
	if strAt(gs, "spec", "networking", "tunnel", "credentialsSecretRef", "name") == secretName {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !tunnelActionCurrent(req.Context(), k, gs, false) {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	if !patchAuthorizedServer(w, req, k, gs, map[string]any{
		"spec": map[string]any{
			"networking": map[string]any{
				"tunnel": map[string]any{
					"credentialsSecretRef": map[string]any{
						"name": secretName,
					},
				},
			},
		},
	}) {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// A scoped client receives only the presence of a usable credential and
// outcomes for the two dedicated operations. Never return the Secret name,
// provider or any of its keys through this projection.
type tunnelCredentialStatus struct {
	Configured bool `json:"configured"`
	CanReplace bool `json:"canReplace"`
	CanRemove  bool `json:"canRemove"`
}

func savedTunnelProvider(gs *unstructured.Unstructured) string {
	provider := strAt(gs, "spec", "networking", "tunnel", "provider")
	if len(tunnelProviderKeys[provider]) == 0 {
		return ""
	}
	if provider == "frp" && !networkDestination(strAt(gs, "spec", "networking", "tunnel", "frp", "serverAddr"), true) {
		return ""
	}
	return provider
}

func tunnelMatchesRecipient(ctx context.Context, gs *unstructured.Unstructured, provider string) bool {
	if access.RuntimeFrom(ctx) == nil {
		return true
	}
	ref, found, err := unstructured.NestedString(gs.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	return err == nil && (!found || ref == gs.GetName()+"-tunnel-auth") && provider != "" && provider == savedTunnelProvider(gs)
}

func hasProviderCredential(sec *corev1.Secret, provider string) bool {
	if sec == nil || len(tunnelProviderKeys[provider]) == 0 {
		return false
	}
	for _, key := range tunnelProviderKeys[provider] {
		if v := sec.Data[key]; len(v) == 0 || string(v) == configRedactedMarker {
			return false
		}
	}
	return true
}

func tunnelStatus(ctx context.Context, k *kube.Client, b access.Binding, gs *unstructured.Unstructured, ref string) tunnelCredentialStatus {
	name := gs.GetName()
	managed := name + "-tunnel-auth"
	if ref != "" && ref != managed || !tunnelKeyAvailable(ctx, k, gs) {
		return tunnelCredentialStatus{}
	}
	sec, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Get(ctx, managed, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) || err == nil && !isServerOwnedSecretObject(sec, name, gs.GetUID()) {
		return tunnelCredentialStatus{}
	}
	if err != nil {
		sec = nil
	}
	provider := savedTunnelProvider(gs)
	replace := access.Request{Action: "tunnelCredentials.replace", Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}:tunnel-credentials"}}
	enabled, _, err := unstructured.NestedBool(gs.Object, "spec", "networking", "tunnel", "enabled")
	return tunnelCredentialStatus{
		Configured: ref == managed && hasProviderCredential(sec, provider),
		CanReplace: tunnelMatchesRecipient(ctx, gs, provider) && (sec == nil || sec.Immutable == nil || !*sec.Immutable) && b.Snapshot.Decide(replace, b.Server.Gates(ctx)).Status == access.Permitted,
		CanRemove:  ref == managed && err == nil && !enabled && mayRemoveTunnelCredential(ctx),
	}
}

// Enabling uses a previously admitted link. A cluster-managed reference
// may have a different name. It still needs the correct owner, purpose and key.
func tunnelReady(ctx context.Context, b access.Binding) bool {
	rt := access.RuntimeFrom(ctx)
	if rt == nil || rt.Registry == nil {
		return false
	}
	k, ok := rt.Registry.Get(b.Server.Target.Cluster)
	if !ok || k == nil || k.Typed == nil {
		return false
	}
	gs := b.Server.Object
	ref := strAt(gs, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	provider := savedTunnelProvider(gs)
	if ref == "" || provider == "" {
		return false
	}
	uses, ok := serverCredentialUses(ctx, k, gs, gs)
	if !ok || !uses.available(gs.GetName(), ref, true) {
		return false
	}
	sec, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Get(ctx, ref, metav1.GetOptions{})
	return err == nil && isServerOwnedSecretObject(sec, gs.GetName(), gs.GetUID()) && hasProviderCredential(sec, provider)
}

// get reports credential status. The mounted panel always has an access binding.
func (h *tunnelCredsHandler) get(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveCluster(w, req, h.reg)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}

	// Check the authorized GameServer before reading its credential reference.
	gs, ok := tunnelServer(w, req, k, ns, name)
	if !ok {
		return
	}

	// Check if credentialsSecretRef is set.
	secretRef, ok, err := getNestedString(gs.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	if b, bound := access.ServerFrom(req.Context()); bound {
		status := tunnelStatus(req.Context(), k, b, gs, secretRef)
		if !tunnelActionCurrent(req.Context(), k, gs, false) {
			httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
			return
		}
		writeJSON(w, status)
		return
	}
	if !ok || secretRef == "" {
		writeJSON(w, getResp{
			Configured: false,
			SecretName: "",
			Keys:       []string{},
		})
		return
	}

	// Check if the Secret exists and infer the provider from its keys.
	secret, err := k.Typed.CoreV1().Secrets(ns).Get(req.Context(), secretRef, metav1.GetOptions{})
	if err != nil || secretRef != name+"-tunnel-auth" || !isServerOwnedSecretObject(secret, name, gs.GetUID()) {
		// Secret referenced but doesn't exist (missing or deleted).
		// Report as not configured.
		writeJSON(w, getResp{
			Configured: false,
			SecretName: secretRef,
			Keys:       []string{},
		})
		return
	}

	// Determine the provider and expected keys from the Secret's keys. The
	// provider named in the GameServer spec wins when its keys are present;
	// otherwise providers are matched in tunnelProviderOrder, so the answer
	// never depends on map iteration order.
	specProvider, _, err := getNestedString(gs.Object, "spec", "networking", "tunnel", "provider")
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	expectedKeys := tunnelKeysForSecret(secret.Data, specProvider)

	writeJSON(w, getResp{
		Configured: true,
		SecretName: secretRef,
		Keys:       expectedKeys,
	})
}

// delete removes the tunnel credential Secret and clears the credentialsSecretRef
// from the GameServer. If the tunnel is currently enabled, delete is rejected
// because the CRD's CEL rule requires credentialsSecretRef when enabled.
func (h *tunnelCredsHandler) delete(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveCluster(w, req, h.reg)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}

	// Check the authorized GameServer before accessing its credentials.
	gs, ok := tunnelServer(w, req, k, ns, name)
	if !ok {
		return
	}

	// Check if tunnel is enabled; if so, refuse the DELETE.
	tunnelEnabled, ok, err := unstructured.NestedBool(gs.Object, "spec", "networking", "tunnel", "enabled")
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if ok && tunnelEnabled {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.credentials_in_use", nil))
		return
	}

	secretRef, ok, err := getNestedString(gs.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	if !ok || secretRef == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// Verify that the secret to delete is actually owned by this GameServer.
	// This prevents an attacker from referencing an arbitrary secret (e.g. backup credentials
	// or another server's secret) and deleting it via this endpoint.
	var checkedSecret *corev1.Secret
	if secretRef != name+"-tunnel-auth" || !tunnelKeyAvailable(req.Context(), k, gs) {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_forbidden", nil))
		return
	}
	existing, err := k.Typed.CoreV1().Secrets(ns).Get(req.Context(), secretRef, metav1.GetOptions{})
	if err == nil {
		if !isServerOwnedSecretObject(existing, name, gs.GetUID()) {
			httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_forbidden", nil))
			return
		}
		checkedSecret = existing
	} else if !apierrors.IsNotFound(err) {
		httperr.Write(w, req, err)
		return
	}

	// Patch the GameServer to clear the credentialsSecretRef first, before deleting the Secret.
	// This ensures the spec stays valid according to the CEL rule.
	if !tunnelActionCurrent(req.Context(), k, gs, true) {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_forbidden", nil))
		return
	}
	if !patchAuthorizedServer(w, req, k, gs, map[string]any{
		"spec": map[string]any{
			"networking": map[string]any{
				"tunnel": map[string]any{
					"credentialsSecretRef": nil,
				},
			},
		},
	}) {
		return
	}

	// Now delete the Secret if it exists. Report the error if deletion fails.
	// A Secret absent at the check must not be deleted if one appears later.
	if checkedSecret != nil {
		err = k.Typed.CoreV1().Secrets(ns).Delete(req.Context(), secretRef, metav1.DeleteOptions{Preconditions: objectDeletePreconditions(checkedSecret)})
		if err != nil && !apierrors.IsNotFound(err) {
			// Secret deletion failed and it wasn't just "not found"; report it.
			httperr.Write(w, req, fmt.Errorf("patched spec but failed to delete credential Secret: %w", err))
			return
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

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

// hasKeys checks if a map[string][]byte contains all of the specified keys.
func hasKeys(m map[string][]byte, keys []string) bool {
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

// tunnelCredentialPatch clears inactive provider keys from both data maps.
// Keep the active provider and any unrelated keys during a rotation. Callers
// must first establish removal authority.
func tunnelCredentialPatch(provider, activeProvider string, values map[string]string) map[string]any {
	stringData := make(map[string]any, len(values))
	for key, val := range values {
		stringData[key] = val
	}
	data := map[string]any{}
	for _, other := range tunnelProviderOrder {
		if other == provider || other == activeProvider {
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
	secretName := serverName + "-tunnel-auth"
	existing, err := k.Typed.CoreV1().Secrets(ns).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get tunnel-auth secret %s/%s: %w", ns, secretName, err)
	}
	if !isServerOwnedSecretObject(existing, serverName, gsUID) {
		return nil
	}
	if prior, bound := access.ServerFrom(ctx); bound {
		current, ok := refreshedServerBinding(ctx, k, prior)
		if !ok || strAt(current.Server.Object, "spec", "networking", "tunnel", "provider") != newProvider ||
			!tunnelKeyAvailable(ctx, k, current.Server.Object) || !mayRemoveTunnelCredential(access.WithBinding(ctx, current)) {
			return nil
		}
	}

	patch := tunnelCredentialPatch(newProvider, "", nil)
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

// tunnelKeysForSecret returns the credential keys of the provider whose keys
// are all present in data: preferred (the GameServer's spec provider) first,
// then each provider in tunnelProviderOrder. It returns nil when none match.
func tunnelKeysForSecret(data map[string][]byte, preferred string) []string {
	if keys, ok := tunnelProviderKeys[preferred]; ok && hasKeys(data, keys) {
		return keys
	}
	for _, p := range tunnelProviderOrder {
		if keys := tunnelProviderKeys[p]; hasKeys(data, keys) {
			return keys
		}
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
	if !ok {
		return access.RuntimeFrom(ctx) == nil
	}
	remove := access.Request{Action: "tunnelCredentials.remove", Operation: sa.Operation{Transport: "HTTP", Name: "DELETE /servers/{name}:tunnel-credentials"}}
	return b.Snapshot.Decide(remove, b.Server.Gates(ctx)).Status == access.Permitted
}

func isServerOwnedSecretObject(sec *corev1.Secret, serverName string, gsUID types.UID) bool {
	return sec != nil && !sa.HasRCONGrant(sec.Annotations) && !serviceCredential(sec.Name, string(sec.Type), sec.Labels) && soleServerOwner(sec, serverName, gsUID)
}

func tunnelActionCurrent(ctx context.Context, k *kube.Client, gs *unstructured.Unstructured, remove bool) bool {
	prior, bound := access.ServerFrom(ctx)
	if !bound {
		return access.RuntimeFrom(ctx) == nil
	}
	current, ok := refreshedServerBinding(ctx, k, prior)
	return ok && prior.Snapshot.SameAuthority(current.Snapshot) && sameModInputs(gs, current.Server.Object) && prior.Server.Target.Template == current.Server.Target.Template &&
		reflect.DeepEqual(prior.Server.ContentTemplate(), current.Server.ContentTemplate()) &&
		(!remove || mayRemoveTunnelCredential(access.WithBinding(ctx, current)))
}
