package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const settingsRevisionHeader = "X-Gameplane-Settings-Revision"

// Keep the complete, unredacted server on the API side. A projected field
// diff cannot detect a change to a hidden credential recipient. The template
// can change independently of the server, including on a catalog reinstall.
func settingsRevisionBinding(b access.Binding, version string) []byte {
	t, server := b.Server.Target, b.Server.Object
	if version == "" || b.Snapshot.UserID <= 0 || t.Cluster == "" || t.RegistrationUID == "" || t.NamespaceUID == "" ||
		!sameServerResult(server, t.Namespace, t.Name, t.UID) {
		return nil
	}
	tmpl := credentialTemplate(b.Server)
	if tmpl == nil {
		return nil
	}
	data, err := json.Marshal([]any{
		b.Snapshot.UserID, t.Cluster, t.RegistrationUID, t.NamespaceUID, version,
		withoutHeartbeat(server), tmpl.GetName(), tmpl.GetUID(), tmpl.Object["spec"],
	})
	if err != nil {
		return nil
	}
	return data
}

func includeSettingsRevision(w http.ResponseWriter, r *http.Request, b access.Binding) {
	server := b.Server.Object
	observed, ok := agentObservation(server)
	if !ok {
		return
	}
	binding := settingsRevisionBinding(b, server.GetResourceVersion())
	if token := auth.SealSettingsRevision(r.Context(), binding, observed); token != "" {
		w.Header().Set(settingsRevisionHeader, token)
	}
}

// Omitting the header retains the exact Kubernetes precondition. Even a
// matching resourceVersion cannot excuse a mismatched proof (e.g. a new
// template). Never relax a client's explicit HTTP precondition.
func matchesSettingsVersion(r *http.Request, b access.Binding, version string) bool {
	current := b.Server.Object.GetResourceVersion()
	if current == "" || version == "" {
		return false
	}
	values := r.Header.Values(settingsRevisionHeader)
	if len(values) == 0 {
		return current == version
	}
	if len(values) != 1 || values[0] == "" {
		return false
	}
	before, valid := auth.OpenSettingsRevision(r.Context(), settingsRevisionBinding(b, version), values[0])
	now, ok := agentObservation(b.Server.Object)
	if !valid || !ok {
		return false
	}
	if current == version {
		return now.Equal(before)
	}
	return !hasSettingsPrecondition(r) && now.After(before)
}

func hasSettingsPrecondition(r *http.Request) bool {
	return len(r.Header.Values("If-Match")) != 0 || len(r.Header.Values("If-Unmodified-Since")) != 0
}

// Use only after confirming that the entire difference is a heartbeat.
// Keep the caller's desired spec and use the observed version for CAS.
func carryServerObservation(desired, live *unstructured.Unstructured) {
	desired.SetResourceVersion(live.GetResourceVersion())
	desired.SetManagedFields(live.GetManagedFields())
	if status, found, err := unstructured.NestedFieldCopy(live.Object, "status"); err == nil && found {
		desired.Object["status"] = status
	} else {
		delete(desired.Object, "status")
	}
}

// A heartbeat can land between the last check and the Kubernetes update.
// Retry that one CAS only, after checking the credential, authority, targets
// and security policy again. No request body, Secret write or audit is replayed.
func updateServerSettings(r *http.Request, k *kube.Client, b access.Binding, desired, prior *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	ctx := r.Context()
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(desired.GetNamespace())
	stored, err := servers.Update(ctx, desired, metav1.UpdateOptions{})
	if !apierrors.IsConflict(err) || ctx.Err() != nil || hasSettingsPrecondition(r) {
		return stored, err
	}
	reviewed := prior.DeepCopy()
	if desired.GetResourceVersion() != reviewed.GetResourceVersion() {
		carryServerObservation(reviewed, desired)
	}
	if !serverDestinationsCurrent(r, k, desired, prior) ||
		validateSecurityRootRule(ctx, access.RuntimeFrom(ctx).Registry, b.Server.Target.Cluster, desired, prior) != nil ||
		settingsWriteStatus(r, k, b, desired, reviewed) != http.StatusOK ||
		desired.GetResourceVersion() == reviewed.GetResourceVersion() {
		return nil, err
	}
	return servers.Update(ctx, desired, metav1.UpdateOptions{})
}
