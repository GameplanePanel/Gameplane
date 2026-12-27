package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

var volumeSnapshotGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}

var errSnapshotSourceUnavailable = errors.New("snapshot data source verification unavailable")

const snapshotUIDAnnotation = "gameplane.local/access-snapshot-uid"

func writeServerValidationError(w http.ResponseWriter, req *http.Request, err error) {
	// A localizable message carries its own status (for example 403 for
	// server.security.forbidden or 422 for server.security.invalid), so it is
	// written as is. Plain errors keep the code chosen below.
	var m *httperr.Message
	if errors.As(err, &m) {
		httperr.WriteMessage(w, req, m)
		return
	}
	code := http.StatusForbidden
	if errors.Is(err, errTemplateRefImmutable) {
		code = http.StatusConflict
	}
	if errors.Is(err, errSnapshotSourceUnavailable) || errors.Is(err, errCustomVersionTemplateUnavailable) ||
		errors.Is(err, errProbeTemplateUnavailable) {
		code = http.StatusServiceUnavailable
	}
	if errors.Is(err, errDNSZonesUnavailable) {
		slog.WarnContext(req.Context(), "server save refused: DNS zones unreadable", "err", err)
		code, err = http.StatusServiceUnavailable, errDNSZonesUnavailable
	}
	httperr.WriteCode(w, req, code, err)
}

func snapshotSelection(source any) (string, bool) {
	if source == nil {
		return "", true
	}
	fields, ok := source.(map[string]any)
	if !ok {
		return "", false
	}
	name, _ := fields["name"].(string)
	// Omission and the CRD default denote the same immutable selection.
	kind, explicit := fields["kind"]
	valid := (!explicit && len(fields) == 1) || (kind == "VolumeSnapshot" && len(fields) == 2)
	return name, valid && len(validation.IsDNS1123Subdomain(name)) == 0
}

func validateSnapshotDataSource(ctx context.Context, k *kube.Client, cluster, namespace string, desired, live *unstructured.Unstructured) error {
	if desired == nil {
		return errSnapshotNotAvailable
	}
	source, _, err := unstructured.NestedFieldNoCopy(desired.Object, "spec", "storage", "dataSource")
	if err != nil {
		return fmt.Errorf("invalid spec.storage.dataSource: %w", err)
	}
	var previous any
	if live != nil {
		previous, _, err = unstructured.NestedFieldNoCopy(live.Object, "spec", "storage", "dataSource")
		if err != nil {
			return fmt.Errorf("read existing spec.storage.dataSource: %w", err)
		}
	}
	name, ok := snapshotSelection(source)
	if !ok {
		return errors.New("spec.storage.dataSource must name a VolumeSnapshot")
	}
	if prev, valid := snapshotSelection(previous); valid && name == prev {
		return nil
	}
	pin, ok := pinPanelWorkload(ctx, k, cluster)
	if !ok || desired.GetNamespace() != "" && desired.GetNamespace() != namespace {
		return errSnapshotNotAvailable
	}
	user := auth.UserFromContext(ctx)
	if !user.Can("servers:write", true, cluster, namespace) || !user.Can("backups:restore", true, cluster, namespace) {
		return errors.New("changing spec.storage.dataSource requires servers:write and backups:restore permissions")
	}
	rt := access.RuntimeFrom(ctx)
	// A caller with a stale browser role must still hold both provisioning
	// permissions in the same snapshot used to authorize this selection.
	current := func(b access.Binding) bool {
		now, err := access.ReloadForCaller(ctx, rt.Store, user.ID, b.Server.Target)
		return err == nil && b.Snapshot.SameAuthority(now) && now.HasFleet("servers:write") && now.HasFleet("backups:restore") &&
			pin.Current(rt.Registry, cluster)
	}
	if live != nil {
		dst, err := rt.RecoveryBinding(ctx, user.ID, cluster, namespace, live.GetName(), string(live.GetUID()))
		if err != nil || live.GetUID() == "" || desired.GetName() != live.GetName() || !sameModInputs(live, dst.Server.Object) ||
			!current(dst) || !recoveryAllowed(ctx, dst, "restores.applyExisting", recoveryOp("POST", "/restores"), nil) {
			return errors.New("snapshot recovery is not permitted on the destination server")
		}
	}
	if source == nil {
		unstructured.RemoveNestedField(desired.Object, "metadata", "annotations", access.RecoveryBackupUID)
		unstructured.RemoveNestedField(desired.Object, "metadata", "annotations", snapshotUIDAnnotation)
		return nil
	}
	if _, err := auth.WorkloadCredentialRole(ctx, rt.Store.DB); err != nil {
		return errSnapshotNotAvailable
	}
	uid, backup, err := activeSnapshot(ctx, k, namespace, name, nil)
	if err != nil {
		return err
	}
	// A direct selection requires the same source views and permissions as a
	// new-server Restore. A caller must not be able to probe another workload.
	src, allowed := storedRestoreSource(ctx, rt, user.ID, cluster, namespace, backup)
	if !allowed || !current(src) || !recoveryAllowed(ctx, src, "restores.createNew", recoveryOp("POST", "/restores"), nil) {
		return errSnapshotNotAvailable
	}
	stampRecovery(desired, snapshotUIDAnnotation, uid)
	stampRecovery(desired, access.RecoveryBackupUID, string(backup.GetUID()))
	return nil
}

var errSnapshotNotAvailable = errors.New("snapshot recovery is not permitted or the snapshot is unavailable")

// Resolve both halves of a CSI capture. When /restores has already loaded
// and authorized the Backup, the snapshot must belong to that exact object.
// Never disclose whether a rejected name belongs to a different workload.
func activeSnapshot(ctx context.Context, k *kube.Client, namespace, name string, backup *unstructured.Unstructured) (string, *unstructured.Unstructured, error) {
	if k == nil || k.Dynamic == nil || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return "", nil, errSnapshotNotAvailable
	}
	snapshot, err := k.Dynamic.Resource(volumeSnapshotGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", nil, snapshotReadError(err)
	}
	if snapshot == nil {
		return "", nil, errSnapshotNotAvailable
	}
	ready, _, _ := unstructured.NestedBool(snapshot.Object, "status", "readyToUse")
	owner := metav1.GetControllerOf(snapshot)
	if snapshot.GetDeletionTimestamp() != nil || snapshot.GetNamespace() != namespace || snapshot.GetName() != name || snapshot.GetUID() == "" ||
		!ready || snapshot.GetAnnotations()["backup.gameplane.local/snapshot-aborted"] == "true" ||
		owner == nil || len(snapshot.GetOwnerReferences()) != 1 || owner.APIVersion != "gameplane.local/v1alpha1" ||
		owner.Kind != "Backup" || len(validation.IsDNS1123Subdomain(owner.Name)) != 0 || owner.UID == "" {
		return "", nil, errSnapshotNotAvailable
	}
	if backup == nil {
		backup, err = k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(namespace).Get(ctx, owner.Name, metav1.GetOptions{})
		if err != nil {
			return "", nil, snapshotReadError(err)
		}
	}
	if backup == nil || backup.GetUID() != owner.UID || backup.GetNamespace() != namespace || backup.GetName() != owner.Name ||
		strAt(backup, "spec", "strategy") != "volume-snapshot" || !currentBackupInputs(ctx, k, backup) ||
		strAt(backup, "status", "phase") != backupPhaseSucceeded || strAt(backup, "status", "snapshotID") != name {
		return "", nil, errSnapshotNotAvailable
	}
	if content := strAt(backup, "status", "volumeSnapshotContentName"); content != "" && content != strAt(snapshot, "status", "boundVolumeSnapshotContentName") {
		return "", nil, errSnapshotNotAvailable
	}
	if raw, present := backup.GetAnnotations()["backup.gameplane.local/snapshot-identity"]; present {
		var identity struct {
			UID string `json:"uid"`
		}
		if json.Unmarshal([]byte(raw), &identity) != nil || identity.UID != string(snapshot.GetUID()) {
			return "", nil, errSnapshotNotAvailable
		}
	}
	return string(snapshot.GetUID()), backup, nil
}

func snapshotReadError(err error) error {
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return errSnapshotNotAvailable
	}
	return fmt.Errorf("%w: %w", errSnapshotSourceUnavailable, err)
}
