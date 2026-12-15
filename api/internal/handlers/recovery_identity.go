package handlers

import (
	"context"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// Preserve legacy backups without an admission pin. A present pin always
// identifies one Secret, even when the name has since been reused.
func currentBackupInputs(ctx context.Context, k *kube.Client, backup *unstructured.Unstructured) bool {
	if backup == nil {
		return false
	}
	annotations := backup.GetAnnotations()
	if backup.GetDeletionTimestamp() != nil || annotations["backup.gameplane.local/snapshot-aborted"] == "true" || annotations["backup.gameplane.local/copy-aborted"] != "" {
		return false
	}
	strategy, _, err := unstructured.NestedString(backup.Object, "spec", "strategy")
	if err != nil || (strategy != "" && strategy != "restic-snapshot" && strategy != "volume-snapshot") {
		return false
	}
	uid, pinned, err := unstructured.NestedString(backup.Object, "metadata", "annotations", access.RecoveryDestinationUID)
	if err != nil {
		return false
	}
	if !pinned {
		return true
	}
	name, ns := strAt(backup, "spec", "repoRef", "name"), backup.GetNamespace()
	if strategy == "volume-snapshot" || k == nil || k.Typed == nil || uid == "" || name == "" || ns == "" {
		return false
	}
	s, err := k.Typed.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	return err == nil && eligibleRepository(s, ns) && s.Name == name && string(s.UID) == uid
}

// A completed Restic backup needs both a snapshot identifier and a repository.
// Older backups omitted the strategy and may predate panel repository pins.
func resticBackupReady(obj *unstructured.Unstructured) bool {
	if obj == nil || strAt(obj, "status", "phase") != backupPhaseSucceeded {
		return false
	}
	strategy, _, err := unstructured.NestedString(obj.Object, "spec", "strategy")
	return err == nil && (strategy == "" || strategy == "restic-snapshot") &&
		strings.TrimSpace(strAt(obj, "status", "snapshotID")) != "" &&
		len(validation.IsDNS1123Subdomain(strAt(obj, "spec", "repoRef", "name"))) == 0
}

func downloadableBackup(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) bool {
	return resticBackupReady(obj) && currentBackupInputs(ctx, k, obj)
}
