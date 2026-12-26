package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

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

// Prune keys for known inactive providers only, preserving unrelated data.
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

// putReq is the request body for PUT /servers/{name}:tunnel-credentials.
type putReq struct {
	Provider string            `json:"provider"`
	Values   map[string]string `json:"values"`
}

// put creates or updates a tunnel credential Secret and patches the GameServer
// to reference it. The Secret is named <server>-tunnel-auth and is owned by
// the GameServer so it is garbage-collected when the server is deleted.
func (h *tunnelCredsHandler) put(w http.ResponseWriter, req *http.Request) {
	target, ok := h.target(w, req)
	if !ok {
		return
	}
	k, gs := target.client, target.binding.Server.Object
	name, ns := gs.GetName(), gs.GetNamespace()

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

	// Create or update the Secret with the credential values.
	secretName := name + "-tunnel-auth"
	if !tunnelMatchesRecipient(gs, body.Provider) || !tunnelKeyAvailable(req.Context(), target.binding, secretName) || !target.current(req, gs) {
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
	written, err := k.Typed.CoreV1().Secrets(ns).Create(req.Context(), desired, metav1.CreateOptions{})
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
		if !validTunnelSecret(existing, gs, secretName) || existing.Immutable != nil && *existing.Immutable {
			httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_conflict", nil))
			return
		}
		if !target.current(req, gs) {
			accountDenied(w, req)
			return
		}

		// Preserve unrelated fields and keep inactive keys unless the editor
		// also has removal authority.
		patch := map[string]any{"stringData": body.Values}
		if mayRemoveTunnelCredential(req.Context()) {
			patch = tunnelCredentialPatch(body.Provider, body.Values)
		}
		patchBytes, mErr := json.Marshal(conditionObjectPatch(patch, existing))
		if mErr != nil {
			httperr.Write(w, req, mErr)
			return
		}
		written, err = k.Typed.CoreV1().Secrets(ns).Patch(
			req.Context(), secretName, types.MergePatchType, patchBytes, metav1.PatchOptions{},
		)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
	}

	// A rotation already has the correct reference. A new link must still
	// refer to the exact owned Secret written above, even if the name was
	// reused while the write was in flight.
	if !validTunnelSecret(written, gs, secretName) {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_conflict", nil))
		return
	}
	if strAt(gs, "spec", "networking", "tunnel", "credentialsSecretRef", "name") == secretName {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	saved, err := k.Typed.CoreV1().Secrets(ns).Get(req.Context(), secretName, metav1.GetOptions{})
	if err != nil || !validTunnelSecret(saved, gs, secretName) || written.UID != saved.UID || written.ResourceVersion != saved.ResourceVersion {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_conflict", nil))
		return
	}
	if !target.current(req, gs) {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	if !target.patchLink(w, req, saved, map[string]any{"name": secretName}) {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// A conflict after a successful Secret write must never repeat that write.
// Retry only the link, once, on a verified heartbeat. Recheck the Secret
// identity and version after the last server read, then check the caller's
// credential and policy without another round trip to the workload cluster.
func (t *tunnelAccess) patchLink(w http.ResponseWriter, r *http.Request, secret *corev1.Secret, ref map[string]any) bool {
	patch := map[string]any{"spec": map[string]any{"networking": map[string]any{
		"tunnel": map[string]any{"credentialsSecretRef": ref},
	}}}
	previous := t.checked
	if !canConditionServer(previous) {
		return accountDenied(w, r)
	}
	if !t.linkCurrent(r, previous, secret) {
		httperr.WriteMessage(w, r, messages.New("server.tunnel.secret_not_owned_conflict", nil))
		return false
	}
	err := patchServerVersion(r, t.client, previous, patch)
	if err == nil {
		return true
	}
	if apierrors.IsConflict(err) && !hasSettingsPrecondition(r) && t.current(r, previous) &&
		onlyAgentHeartbeatChanged(previous, t.checked) && t.linkCurrent(r, t.checked, secret) {
		return patchAuthorizedServer(w, r, t.client, t.checked, patch)
	}
	httperr.Write(w, r, err)
	return false
}

func (t *tunnelAccess) linkCurrent(r *http.Request, server *unstructured.Unstructured, checked *corev1.Secret) bool {
	if !t.sameSecret(r, server, checked) {
		return false
	}
	rt := access.RuntimeFrom(r.Context())
	if !accessRuntimeReady(rt) || rt.Registry != t.registry {
		return false
	}
	b := t.binding
	latest, err := access.ReloadForCaller(r.Context(), rt.Store, b.Snapshot.UserID, b.Server.Target)
	client, ok := t.registry.Get(b.Server.Target.Cluster)
	return err == nil && ok && client == t.client && b.Snapshot.SameAuthority(latest) && r.Context().Err() == nil
}

func (t *tunnelAccess) sameSecret(r *http.Request, server *unstructured.Unstructured, checked *corev1.Secret) bool {
	name := server.GetName() + "-tunnel-auth"
	live, err := t.client.Typed.CoreV1().Secrets(server.GetNamespace()).Get(r.Context(), name, metav1.GetOptions{})
	if checked == nil {
		return apierrors.IsNotFound(err)
	}
	return err == nil && validTunnelSecret(live, server, name) && checked.UID == live.UID && checked.ResourceVersion == live.ResourceVersion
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
	if provider == "frp" && (!networkDestination(strAt(gs, "spec", "networking", "tunnel", "frp", "serverAddr"), true) || !validSavedRelayTrust(gs)) {
		return ""
	}
	return provider
}

func tunnelMatchesRecipient(gs *unstructured.Unstructured, provider string) bool {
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
	if ref != "" && ref != managed || !tunnelKeyAvailable(ctx, b, managed) {
		return tunnelCredentialStatus{}
	}
	sec, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Get(ctx, managed, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) || err == nil && !validTunnelSecret(sec, gs, managed) {
		return tunnelCredentialStatus{}
	}
	if err != nil {
		sec = nil
	}
	provider := savedTunnelProvider(gs)
	enabled, _, err := unstructured.NestedBool(gs.Object, "spec", "networking", "tunnel", "enabled")
	return tunnelCredentialStatus{
		Configured: ref == managed && hasProviderCredential(sec, provider),
		CanReplace: tunnelMatchesRecipient(gs, provider) && (sec == nil || sec.Immutable == nil || !*sec.Immutable) && tunnelAllowed(ctx, b, http.MethodPut),
		CanRemove:  ref == managed && err == nil && !enabled && tunnelAllowed(ctx, b, http.MethodDelete),
	}
}

// Enabling uses a previously admitted link. A cluster-managed reference
// may have a different name. It still needs the correct owner, purpose and key.
func tunnelReady(ctx context.Context, b access.Binding) bool {
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || b.Server.Object == nil {
		return false
	}
	k, ok := rt.Registry.Get(b.Server.Target.Cluster)
	if !ok || !workloadClientReady(k) {
		return false
	}
	gs := b.Server.Object
	ref := strAt(gs, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	provider := savedTunnelProvider(gs)
	if ref == "" || provider == "" || !tunnelKeyAvailable(ctx, b, ref) {
		return false
	}
	sec, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Get(ctx, ref, metav1.GetOptions{})
	return err == nil && validTunnelSecret(sec, gs, ref) && hasProviderCredential(sec, provider)
}

// get reports only the saved provider's credential status and permitted
// operations. Recheck the read after the Kubernetes Secret lookup.
func (h *tunnelCredsHandler) get(w http.ResponseWriter, req *http.Request) {
	target, ok := h.target(w, req)
	if !ok {
		return
	}
	gs := target.binding.Server.Object
	ref, _, err := getNestedString(gs.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	status := tunnelStatus(req.Context(), target.client, target.binding, gs, ref)
	if !target.current(req, gs) {
		accountDenied(w, req)
		return
	}
	writeJSON(w, status)
}

// delete removes the tunnel credential Secret and clears the credentialsSecretRef
// from the GameServer. If the tunnel is currently enabled, delete is rejected
// because the CRD's CEL rule requires credentialsSecretRef when enabled.
func (h *tunnelCredsHandler) delete(w http.ResponseWriter, req *http.Request) {
	target, ok := h.target(w, req)
	if !ok {
		return
	}
	k, gs := target.client, target.binding.Server.Object
	name, ns := gs.GetName(), gs.GetNamespace()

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
	if secretRef != name+"-tunnel-auth" || !tunnelKeyAvailable(req.Context(), target.binding, secretRef) {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_forbidden", nil))
		return
	}
	existing, err := k.Typed.CoreV1().Secrets(ns).Get(req.Context(), secretRef, metav1.GetOptions{})
	if err == nil {
		if !validTunnelSecret(existing, gs, secretRef) {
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
	if !target.current(req, gs) {
		httperr.WriteMessage(w, req, messages.New("server.tunnel.secret_not_owned_forbidden", nil))
		return
	}
	if !target.patchLink(w, req, checkedSecret, nil) {
		return
	}

	// Now delete the Secret if it exists. Report the error if deletion fails.
	// A Secret absent at the check must not be deleted if one appears later.
	if checkedSecret != nil {
		// A successful unlink changes the resource version. Confirm the
		// expected post-patch spec and caller again before deleting the key.
		unlinked := gs.DeepCopy()
		unlinked.SetResourceVersion("")
		unstructured.RemoveNestedField(unlinked.Object, "spec", "networking", "tunnel", "credentialsSecretRef")
		if !target.current(req, unlinked) {
			accountDenied(w, req)
			return
		}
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
