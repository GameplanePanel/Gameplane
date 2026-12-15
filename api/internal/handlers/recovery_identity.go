package handlers

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// Preserve legacy backups without an admission pin. A present pin always
// identifies one Secret, even when the name has since been reused.
func currentBackupInputs(ctx context.Context, k *kube.Client, backup *unstructured.Unstructured) bool {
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
	return err == nil && isDestination(s) && s.DeletionTimestamp == nil && s.Namespace == ns && s.Name == name && string(s.UID) == uid
}

func downloadableBackup(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) bool {
	return strAt(obj, "status", "phase") == backupPhaseSucceeded && strAt(obj, "spec", "strategy") != "volume-snapshot" && currentBackupInputs(ctx, k, obj)
}
