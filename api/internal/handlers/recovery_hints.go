package handlers

import (
	"context"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// A source hint cannot authorize a destination. The exact preview and POST
// additionally bind the chosen name, resulting workload and destination.
func backupHints(ctx context.Context, k *kube.Client, b access.Binding, obj *unstructured.Unstructured) (download, restore bool) {
	if !isPanelSession(ctx) || k == nil || k.Dynamic == nil || strAt(obj, "status", "phase") != backupPhaseSucceeded ||
		!recoveryAllowed(ctx, b, "backups.download", access.Projection("backups.download"), nil) {
		return false, false
	}
	if strAt(obj, "spec", "strategy") != "volume-snapshot" {
		ready := downloadableBackup(ctx, k, obj)
		return ready && recoveryAllowed(ctx, b, "backups.download", recoveryOp("GET", "/backups/{name}:download"), nil), ready
	}
	src, ok := prepareCSISource(ctx, k, b, obj, "")
	return false, ok && validateServerReferences(access.WithBinding(ctx, b), k, b.Server.Target.Cluster, b.Server.Target.Namespace, src.clone, b.Server.Object) == nil
}

type csiSource struct {
	clone, template *unstructured.Unstructured
	snapshotUID     string
}

// Reuse the same source copy checks in the read-only hint and admission.
// The target name is intentionally absent until a user proposes one.
func prepareCSISource(ctx context.Context, k *kube.Client, src access.Binding, backup *unstructured.Unstructured, target string) (csiSource, bool) {
	if !recoveryAllowed(ctx, src, "restores.createNew", recoveryOp("POST", "/restores"), nil) ||
		!copySettingsVisible(ctx, src, src.Server.Object, true) {
		return csiSource{}, false
	}
	ns := src.Server.Target.Namespace
	uid, _, err := activeSnapshot(ctx, k, ns, strAt(backup, "status", "snapshotID"), backup)
	if err != nil || strAt(backup, "status", "volumeSnapshotContentName") == "" {
		return csiSource{}, false
	}
	template := strAt(src.Server.Object, "spec", "templateRef", "name")
	tmpl, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(ctx, template, metav1.GetOptions{})
	if err != nil || tmpl == nil || tmpl.GetName() != template || tmpl.GetNamespace() != "" || tmpl.GetUID() == "" || tmpl.GetDeletionTimestamp() != nil {
		return csiSource{}, false
	}
	effective, err := k.EffectiveGameTemplate(ctx, src.Server.Object)
	if err != nil || effective == nil || tmpl.GetGeneration() <= 0 || src.Server.Object.GetGeneration() <= 0 {
		return csiSource{}, false
	}
	if !src.Snapshot.HasFleet("templates:read") && (effective.GetUID() == "" || effective.GetUID() != tmpl.GetUID()) {
		return csiSource{}, false
	}
	clone := src.Server.Object.DeepCopy()
	clone.SetName(target)
	clone.SetUID("")
	clone.SetResourceVersion("")
	clone.SetAnnotations(nil)
	clone.SetOwnerReferences(nil)
	unstructured.RemoveNestedField(clone.Object, "status")
	// The restore worker selects the authorized backup's snapshot.
	unstructured.RemoveNestedField(clone.Object, "spec", "storage", "dataSource")
	clearCaptureOptIns(clone)
	clearCopiedContentControls(clone)
	if !prepareContentEnvironment(ctx, k, clone, src.Server.Object, true) {
		return csiSource{}, false
	}

	if permitProvisionAt(ctx, k, src.Server.Target.Cluster, ns, clone) != nil ||
		newConfigRuleCache(k).validateCloneConfig(ctx, src.Server.Object, clone) != nil {
		return csiSource{}, false
	}
	return csiSource{clone, tmpl, uid}, true
}

func scheduleHints(ctx context.Context, k *kube.Client, b access.Binding, obj *unstructured.Unstructured) (toggle, remove, open bool) {
	if !isPanelSession(ctx) || k == nil || k.Dynamic == nil || obj.GetDeletionTimestamp() != nil {
		return false, false, false
	}
	if serverOwnedSchedule(obj) {
		target := b.Server.Target
		return false, false, b.Snapshot.FullBaselineRead() && b.Snapshot.HasFleet("servers:write") && soleServerOwner(obj, target.Name, types.UID(target.UID))
	}
	remove = recoveryAllowed(ctx, b, "schedules.delete", recoveryOp("DELETE", "/schedules/{name}"), nil)
	suspended, _, err := unstructured.NestedBool(obj.Object, "spec", "suspend")
	proposal := obj.DeepCopy()
	if err != nil || obj.GetResourceVersion() == "" || unstructured.SetNestedField(proposal.Object, !suspended, "spec", "suspend") != nil {
		return false, remove, false
	}
	_, toggle = authorizeRecoveryEffects(ctx, k, b, b, "schedules", recoveryOp("PUT", "/schedules/{name}"), proposal, obj)
	return toggle, remove, false
}

// Evaluate the persisted job diff and return the exact destination identity.
// A caller may pause an unsafe job without approving its repository again.
func authorizeRecoveryEffects(ctx context.Context, k *kube.Client, old, next access.Binding, kind string, request sa.Operation, obj, live *unstructured.Unstructured) (string, bool) {
	var ids []string
	if kind == "schedules" {
		var before map[string]any
		if live != nil {
			before, _, _ = unstructured.NestedMap(live.Object, "spec")
		}
		after, _, _ := unstructured.NestedMap(obj.Object, "spec")
		var ok bool
		ids, ok = access.ScheduleChanges(before, after)
		if !ok || len(ids) == 0 || (!pauseOnly(ids) && !validBackupSchedule(strAt(obj, "spec", "schedule"))) {
			return "", false
		}
	} else {
		ids = []string{"backups.create"}
	}
	for _, id := range ids {
		checkOp := request
		// The initial destructive policy is checked alongside schedule creation.
		if id == "schedules.retention" && live == nil {
			checkOp = access.Projection(id)
		}
		if !recoveryAllowed(ctx, next, id, checkOp, obj) {
			return "", false
		}
		if id == "schedules.retarget" && !recoveryAllowed(ctx, old, id, request, obj) {
			return "", false
		}
	}
	var selectedUID string
	if !pauseOnly(ids) {
		var previous string
		if live != nil {
			previous = strAt(live, "spec", "repoRef", "name")
		}
		uid, ok := approvedScheduleRepository(ctx, k, next, obj, previous, live)
		if !ok {
			return "", false
		}
		a := obj.GetAnnotations()
		delete(a, access.RecoveryDestinationUID)
		obj.SetAnnotations(a)
		stampRecovery(obj, access.RecoveryDestinationUID, uid)
		selectedUID = uid
	}
	stampRecovery(obj, access.RecoveryServerUID, next.Server.Target.UID)

	return selectedUID, true
}

// The same checks can resolve several servers. Repeat the live UID, owner
// and effective policy checks for all of them before dispatching any write.
func (c *collectionRead) recoveryCurrent(ctx context.Context) bool {
	if c == nil || len(c.seen) == 0 || !isPanelSession(ctx) {
		return false
	}
	for _, snap := range c.seen {
		target := snap.Target
		live, err := c.rt.Resolve(ctx, target.Cluster, target.Namespace, target.Name)
		if err != nil || !reflect.DeepEqual(live.Target, target) {
			return false
		}
	}
	_, ok := c.current(ctx)
	return ok && len(c.stale) == 0
}
