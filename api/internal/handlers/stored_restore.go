package handlers

import (
	"context"
	"net/http"
	"reflect"
	"strconv"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// A restore exposes the stored bytes even when CSI never exports an archive.
// Check download (including backups.view) on the verified source, independently
// of the caller's rights on the destination or a client-uploaded archive.
func storedRestoreSource(ctx context.Context, rt *access.Runtime, actor int64, cl, ns string, backup *unstructured.Unstructured) (access.Binding, bool) {
	if !accessRuntimeReady(rt) || actor <= 0 || backup == nil {
		return access.Binding{}, false
	}
	src, err := rt.ChildBinding(ctx, actor, cl, ns, "backups", backup)
	return src, err == nil && recoveryAllowed(ctx, src, "backups.download", access.Projection("backups.download"), nil)
}

func admitStoredRestore(r *http.Request, read *collectionRead, actor int64, target string, obj, live *unstructured.Unstructured, content *registryHandler) bool {
	ctx := r.Context()
	k, rt, ns, cl := read.k, read.rt, read.id.Namespace, read.id.Cluster
	if live != nil {
		b, err := rt.ChildBinding(ctx, actor, cl, ns, "restores", live)
		var restore kube.Restore
		if err != nil || !read.record(b.Server.Object, b.Snapshot) || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) ||
			runtime.DefaultUnstructuredConverter.FromUnstructured(live.Object, &restore) != nil || !restore.AwaitingConfirmation(obj.GetGeneration()) {
			return false
		}
		after, _, _ := unstructured.NestedMap(obj.Object, "spec")
		before, _, _ := unstructured.NestedMap(live.Object, "spec")
		up, ok := before["upload"].(map[string]any)
		if !ok {
			return false
		}
		update, ok := after["upload"].(map[string]any)
		if !ok || update["confirmed"] != true {
			return false
		}
		up["confirmed"] = true
		if strAt(live, "status", "upload", "topFolder") != "" {
			choice, ok := update["dropTopFolder"].(bool)
			if !ok {
				return false
			}
			up["dropTopFolder"] = choice
		}
		return reflect.DeepEqual(before, after) && recoveryAllowed(ctx, b, "restores.applyExisting", recoveryOp("PUT", "/restores/{name}"), nil)
	}
	// Uploaded restores enter only through the staging endpoint.
	if _, ok, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "upload"); ok || err != nil {
		return false
	}
	backupName := strAt(obj, "spec", "backupRef", "name")
	if backupName == "" {
		return false
	}
	backup, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Get(ctx, backupName, metav1.GetOptions{})
	if err != nil || backup == nil || backup.GetNamespace() != ns || backup.GetName() != backupName || backup.GetUID() == "" || strAt(backup, "status", "phase") != backupPhaseSucceeded || !recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", string(backup.GetUID())) {
		return false
	}
	src, ok := storedRestoreSource(ctx, rt, actor, cl, ns, backup)
	if !ok || !read.record(src.Server.Object, src.Snapshot) || !currentBackupInputs(ctx, k, backup) {
		return false
	}
	stampRecovery(obj, access.RecoveryBackupUID, string(backup.GetUID()))
	stampRecovery(obj, access.RecoverySourceUID, src.Server.Target.UID)
	if strAt(backup, "spec", "strategy") == "volume-snapshot" {
		user := auth.UserFromContext(ctx)
		if user == nil || user.ID != actor || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", src.Server.Target.UID) {
			return false
		}
		prepared, ok := prepareCSISource(ctx, k, src, backup, target)
		if !ok {
			return false
		}
		clone, tmpl := prepared.clone, prepared.template
		stampRecovery(obj, snapshotUIDAnnotation, prepared.snapshotUID)
		_, err = k.GetServer(ctx, ns, target)
		if !apierrors.IsNotFound(err) {
			return false
		}
		copiedSpec, found, err := unstructured.NestedMap(clone.Object, "spec")
		if err != nil || !found {
			return false
		}
		if err := validateGameServer(access.WithBinding(ctx, src), k, cl, ns, target, clone, nil, src.Server.Object); err != nil {
			return false
		}
		if err := validateSecurityRootRule(ctx, rt.Registry, cl, clone, nil); err != nil {
			return false
		}
		// The controller clones the source spec. A create-time sanitizer must not
		// authorize a value that the worker would subsequently copy unsanitized.
		if !reflect.DeepEqual(copiedSpec, clone.Object["spec"]) || !content.admitInitialContent(r, k, clone, &src, true) ||
			!serverDestinationsCurrent(r, k, clone, nil) || currentSecurityOverride(r, k, clone, nil) != nil || !stampInitialContent(clone, obj) {
			return false
		}
		stampRecovery(obj, access.RecoveryDestinationUID, clone.GetAnnotations()[access.RecoveryDestinationUID])
		stampRecovery(obj, "gameplane.local/access-creator-id", strconv.FormatInt(actor, 10))
		stampRecovery(obj, "gameplane.local/access-creator-name", user.Username)
		stampRecovery(obj, "gameplane.local/access-source-generation", strconv.FormatInt(src.Server.Object.GetGeneration(), 10))
		stampRecovery(obj, "gameplane.local/access-template-uid", string(tmpl.GetUID()))
		stampRecovery(obj, "gameplane.local/access-template-generation", strconv.FormatInt(tmpl.GetGeneration(), 10))
		annotations := obj.GetAnnotations()
		annotations["gameplane.local/access-template-revision"] = src.Server.Object.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation]
		obj.SetAnnotations(annotations)
		return true
	}
	if !resticBackupReady(backup) {
		return false
	}
	dst, err := rt.RecoveryBinding(ctx, actor, cl, ns, target, "")
	if err != nil || !read.record(dst.Server.Object, dst.Snapshot) || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", dst.Server.Target.UID) || !recoveryAllowed(ctx, dst, "restores.applyExisting", recoveryOp("POST", "/restores"), nil) {
		return false
	}
	stampRecovery(obj, access.RecoveryServerUID, dst.Server.Target.UID)
	stampRecoveryPoint(ctx, k, dst, obj)
	return destinationIdentityMatches(r, obj.GetAnnotations()["gameplane.local/access-recovery-point-uid"])
}
