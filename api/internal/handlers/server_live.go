package handlers

import (
	"context"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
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
	return ok && b.Snapshot.SameAuthority(live.Snapshot) &&
		reflect.DeepEqual(b.Server.ContentTemplate(), live.Server.ContentTemplate()) &&
		sameModInputs(b.Server.Object, live.Server.Object) &&
		reflect.DeepEqual(b.Server.Object.GetAnnotations(), live.Server.Object.GetAnnotations()) &&
		reflect.DeepEqual(b.Server.Object.GetLabels(), live.Server.Object.GetLabels())
}

func settingsWriteCurrent(ctx context.Context, k *kube.Client, b access.Binding, desired, prior *unstructured.Unstructured) bool {
	if !settingsAuthorityCurrent(ctx, k, b) {
		return false
	}
	// Field selections are separate from the server authority snapshot.
	checked := desired.DeepCopy()
	if validateSecurityOverride(ctx, b.Server.Target.Cluster, b.Server.Target.Namespace, checked, prior) != nil {
		return false
	}
	return reflect.DeepEqual(checked.Object["spec"], desired.Object["spec"])
}
