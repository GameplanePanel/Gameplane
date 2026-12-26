package handlers

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A clone may copy the retention default, but it can never carry an opt-in
// for collecting packets or running a worker with elevated host privileges.
func clearCaptureOptIns(obj *unstructured.Unstructured) {
	unstructured.RemoveNestedField(obj.Object, "spec", "capture", "enabled")
	unstructured.RemoveNestedField(obj.Object, "spec", "capture", "nodeDiagnostic")
	if m, ok, err := unstructured.NestedMap(obj.Object, "spec", "capture"); err == nil && ok && len(m) == 0 {
		unstructured.RemoveNestedField(obj.Object, "spec", "capture")
	}
}

func canSetCaptureRetention(ctx context.Context, k *kube.Client, u *auth.User, b access.Binding) bool {
	t := b.Server.Target
	if u == nil || b.Snapshot.UserID != u.ID || !b.Snapshot.FullBaselineRead() || !b.Snapshot.HasFleet("servers:write") || !b.Snapshot.CaptureView(b.Server.Gates(ctx)) {
		return false
	}
	read := rbac.CaptureOperation(u, t.Cluster, t.Namespace, "read")
	server := read.Server && b.Snapshot.HasFleetAt("captures:manage", true) && u.Can("captures:manage", true, t.Cluster, t.Namespace)
	node := read.Node && b.Snapshot.HasFleetAt("captures:manage", false) && u.Can("captures:manage", true, t.Cluster, "")
	if server == node {
		return server
	}
	mode := currentCaptureBackend(ctx, k, b.Server.Object)
	return mode == "server" && server || mode == "node" && node
}

// Generic updates can change retention. Both opt-ins use their dedicated
// routes, which also enforce feature, audit and active capture checks.
func protectCaptureSettings(ctx context.Context, k *kube.Client, cluster, ns string, desired, live *unstructured.Unstructured) error {
	var old map[string]any
	var err error
	if live != nil {
		old, _, err = unstructured.NestedMap(live.Object, "spec", "capture")
		if err != nil {
			return fmt.Errorf("read stored capture settings: %w", err)
		}
	}
	next, present, err := unstructured.NestedMap(desired.Object, "spec", "capture")
	if err != nil {
		return fmt.Errorf("invalid capture settings: %w", err)
	}
	if !present {
		if old != nil {
			if err := unstructured.SetNestedMap(desired.Object, old, "spec", "capture"); err != nil {
				return fmt.Errorf("preserve capture settings: %w", err)
			}
		}
		return nil
	}
	if reflect.DeepEqual(old, next) {
		return nil
	}
	for _, field := range []string{"nodeDiagnostic", "enabled"} {
		previous, _ := old[field].(bool)
		if value, found := next[field]; found {
			if value != previous {
				if field == "nodeDiagnostic" {
					return errors.New("change the node diagnostic exception through the administrator capture-node-enable/capture-node-disable action")
				}
				return errors.New("change packet capture through the capture-enable/capture-disable action")
			}
		} else if previous {
			if err := unstructured.SetNestedField(desired.Object, true, "spec", "capture", field); err != nil {
				return fmt.Errorf("preserve capture opt-in: %w", err)
			}
		}
	}
	for field := range next {
		if field != "enabled" && field != "nodeDiagnostic" && field != "retentionSeconds" {
			return errors.New("unsupported capture setting")
		}
	}
	ttl, found := next["retentionSeconds"]
	if found {
		if n, ok := ttl.(int64); !ok || n < 60 || n > 604800 {
			return errors.New("capture retention must be between 60 and 604800 seconds")
		}
	}
	if ttl == old["retentionSeconds"] {
		return nil
	}
	u := auth.UserFromContext(ctx)
	if u == nil || u.ID <= 0 || !u.Can("captures:manage", true, cluster, ns) {
		return errors.New("modifying capture settings requires captures:manage permission")
	}
	if live != nil {
		rt := access.RuntimeFrom(ctx)
		if !accessRuntimeReady(rt) {
			return errScopeDenied
		}
		b, ok := boundWorkloadAt(ctx, rt.Registry, k, cluster, ns, live.GetName())
		if !ok || b.ReadCurrent == nil || b.Server.Target.UID != string(live.GetUID()) ||
			live.GetResourceVersion() == "" || b.Server.Object.GetResourceVersion() != live.GetResourceVersion() {
			return errScopeDenied
		}
		current, ok := b.ReadCurrent(ctx)
		if !ok || current.Server.Object == nil || current.Server.Object.GetResourceVersion() != live.GetResourceVersion() ||
			!canSetCaptureRetention(ctx, k, u, current) {
			return errScopeDenied
		}
	}
	return nil
}
