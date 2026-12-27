package handlers

import (
	"context"
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Recheck the original credential, route and exact placement after a slow
// request. Body-dependent permissions must be verified against both snapshots.
func refreshedServerBinding(ctx context.Context, k *kube.Client, prior access.Binding) (access.Binding, bool) {
	rt := access.RuntimeFrom(ctx)
	if rt == nil || rt.Registry == nil || rt.Store == nil || !ws.StreamAuthorized(ctx) {
		return access.Binding{}, false
	}
	t := prior.Server.Target
	live, err := rt.RecoveryBinding(ctx, prior.Snapshot.UserID, t.Cluster, t.Namespace, t.Name, t.UID)
	client, found := rt.Registry.Get(t.Cluster)
	return live, err == nil && found && client == k && k != nil && t.UID != "" && t.RegistrationUID == live.Server.Target.RegistrationUID &&
		t.NamespaceUID == live.Server.Target.NamespaceUID && ctx.Err() == nil
}

// Validation may block on a provider, template, or a protected object.
// Keep both snapshots and the exact effective workload in agreement. The
// final Kubernetes update still carries the checked UID and resourceVersion.
func settingsAuthorityCurrent(ctx context.Context, k *kube.Client, b access.Binding) bool {
	live, ok := refreshedServerBinding(ctx, k, b)
	return ok && sameSettingsAuthority(b, live)
}

func sameSettingsAuthority(b, live access.Binding) bool {
	return sameSettingsPolicy(b, live) && sameSettingsMetadata(b, live)
}

func sameSettingsPolicy(b, live access.Binding) bool {
	return b.Snapshot.SameAuthority(live.Snapshot) &&
		sameSettingsTemplate(b.Server, live.Server) &&
		sameModInputs(b.Server.Object, live.Server.Object)
}

func sameSettingsTemplate(a, b access.Server) bool {
	x, xErr := a.ResolvedTemplate()
	y, yErr := b.ResolvedTemplate()
	if xErr != nil || yErr != nil {
		return xErr != nil && yErr != nil && reflect.DeepEqual(a.ContentTemplate(), b.ContentTemplate())
	}
	return x.GetName() == y.GetName() && x.GetUID() == y.GetUID() && x.GetDeletionTimestamp() == nil && y.GetDeletionTimestamp() == nil &&
		reflect.DeepEqual(x.Object["spec"], y.Object["spec"])
}

func sameSettingsMetadata(b, live access.Binding) bool {
	return reflect.DeepEqual(b.Server.Object.GetAnnotations(), live.Server.Object.GetAnnotations()) &&
		reflect.DeepEqual(b.Server.Object.GetLabels(), live.Server.Object.GetLabels())
}

func settingsWriteStatus(r *http.Request, k *kube.Client, b access.Binding, desired, prior *unstructured.Unstructured) int {
	ctx := r.Context()
	live, ok := refreshedServerBinding(ctx, k, b)
	if !ok || prior == nil || live.Server.Object.GetResourceVersion() == "" {
		return http.StatusForbidden
	}
	// An ordinary settings request has no stream session guard. Verify the
	// original browser credential even when the role itself did not change.
	if _, err := auth.WorkloadCredentialRole(ctx, access.RuntimeFrom(ctx).Store.DB); err != nil {
		return http.StatusForbidden
	}
	// Only advance over a verified heartbeat while admission is in flight.
	// Changes to other status, owner, metadata or spec still conflict.
	if prior.GetResourceVersion() != live.Server.Object.GetResourceVersion() &&
		(hasSettingsPrecondition(r) || credentialTemplate(b.Server) == nil || credentialTemplate(live.Server) == nil ||
			!onlyAgentHeartbeatChanged(prior, live.Server.Object)) {
		return http.StatusConflict
	}
	if !sameSettingsAuthority(b, live) {
		return http.StatusForbidden
	}
	// Field selections are separate from the server authority snapshot.
	checked := desired.DeepCopy()
	if validateSecurityOverride(ctx, b.Server.Target.Cluster, b.Server.Target.Namespace, checked, prior) != nil {
		return http.StatusForbidden
	}
	if !reflect.DeepEqual(checked.Object["spec"], desired.Object["spec"]) {
		return http.StatusForbidden
	}
	if desired.GetResourceVersion() != live.Server.Object.GetResourceVersion() {
		carryServerObservation(desired, live.Server.Object)
	}
	return http.StatusOK
}
