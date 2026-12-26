package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// recoveryPointSource is what a recovery point captures and where it goes.
type recoveryPointSource struct {
	// RepoSecretName is the repository Secret. Empty means the target has no
	// usable repository: no recovery point is taken and SkipMessage says why.
	RepoSecretName string
	// Approval carries the destination UID through the worker and cleanup.
	Approval map[string]string
	// Volumes are the all-data roots to capture. Nil captures the primary
	// data claim at /data, the legacy layout.
	Volumes []gameplanev1alpha1.BackupVolumeCoverage
	// SkipReason and SkipMessage fill the RecoveryPoint=False condition when
	// RepoSecretName is empty.
	SkipReason  string
	SkipMessage string
}

// Preserve the data about to be overwritten, including all pinned v2 roots.
// Only non-panel Restores may use the historical source repository default.
func (r *RestoreReconciler) resticRecoveryPointSource(ctx context.Context, rs *gameplanev1alpha1.Restore, src *gameplanev1alpha1.Backup, gs *gameplanev1alpha1.GameServer) (recoveryPointSource, error) {
	want := recoveryPointSource{SkipReason: "NoRepository", SkipMessage: "source backup has no restic repository"}
	if rs.Status.RecoveryPlan != nil {
		want.Volumes = rs.Status.RecoveryPlan.Volumes
	}
	_, scoped := rs.Annotations[accessSourceServerUID]
	_, bound := rs.Annotations[accessBackupUID]
	if !scoped && !bound {
		if src.Spec.RepoRef != nil {
			want.RepoSecretName = src.Spec.RepoRef.Name
		}
		if uid, pinned := src.Annotations[accessDestinationUID]; pinned {
			want.Approval = map[string]string{accessDestinationUID: uid}
		}
		return want, nil
	}
	name, uid := rs.Annotations[pointDestinationName], rs.Annotations[pointDestinationUID]
	if name == "" || uid == "" || rs.Annotations[accessServerUID] == "" || !matchesAccessPin(rs.Annotations, accessServerUID, gs) {
		return want, fmt.Errorf("target has no approved recovery point destination: %w", errRefNotOwned)
	}
	policy := gs.Spec.BackupPolicy
	pin, pinned := gs.Annotations[accessDestinationUID]
	if policy != nil && policy.RepoRef.Name != name || pinned && (policy == nil || pin != uid) {
		return want, fmt.Errorf("target backup policy changed after review: %w", errRefNotOwned)
	}
	want.RepoSecretName = name
	want.Approval = map[string]string{accessDestinationUID: uid}
	ok, err := readApprovedDestination(ctx, r.apiReader(), rs.Namespace, &gameplanev1alpha1.SecretKeySelector{Name: name}, want.Approval)
	if err != nil {
		return want, err
	}
	if !ok {
		return want, fmt.Errorf("target recovery point destination is no longer available: %w", errRefNotOwned)
	}
	return want, nil
}

// uploadRecoveryPointSource captures every target volume of an upload restore.
// It writes to the server's own backup repository (spec.backupPolicy.repoRef)
// when that Secret exists with both repo and password, and otherwise to the
// namespace's backup destination. With neither it returns an empty
// RepoSecretName and the upload runs as before.
func (r *RestoreReconciler) uploadRecoveryPointSource(
	ctx context.Context, namespace string, gs *gameplanev1alpha1.GameServer, volumes []uploadVolume,
) (recoveryPointSource, error) {
	repo, ownIncomplete, err := r.ownBackupRepo(ctx, namespace, gs)
	if err != nil {
		return recoveryPointSource{}, err
	}
	var incomplete []string
	if repo == "" {
		repo, incomplete, err = r.backupDestinationRepo(ctx, namespace)
		if err != nil {
			return recoveryPointSource{}, err
		}
	}
	if repo == "" {
		return recoveryPointSource{SkipReason: "NoBackupDestination", SkipMessage: uploadSkipMessage(ownIncomplete, incomplete)}, nil
	}
	coverage := make([]gameplanev1alpha1.BackupVolumeCoverage, 0, len(volumes))
	for _, v := range volumes {
		coverage = append(coverage, gameplanev1alpha1.BackupVolumeCoverage{
			LogicalName:    v.LogicalName,
			SnapshotRoot:   "/volumes/" + v.LogicalName,
			ClaimName:      v.ClaimName,
			Included:       true,
			Classification: "data",
		})
	}
	want := recoveryPointSource{RepoSecretName: repo, Volumes: coverage}
	if gs != nil {
		if uid, pinned := gs.Annotations[accessDestinationUID]; pinned {
			want.Approval = map[string]string{accessDestinationUID: uid}
		}
	}
	return want, nil
}

// uploadSkipMessage explains why an upload restore runs without a recovery
// point. A Secret without repo or password (for example a destination saved
// under the old url key) cannot be used by any restic Job; it is named rather
// than skipped silently. Saving it again in the dashboard fixes a destination.
func uploadSkipMessage(ownIncomplete string, incomplete []string) string {
	var reasons []string
	if ownIncomplete != "" {
		reasons = append(reasons, fmt.Sprintf("the server's backup repository %s lacks the repo or password key", ownIncomplete))
	}
	if len(incomplete) > 0 {
		reasons = append(reasons, fmt.Sprintf("backup destination %s lacks the repo or password key (save it again in the dashboard)",
			strings.Join(incomplete, ", ")))
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "no backup destination in this namespace")
	}
	return strings.Join(reasons, "; ") + ", so the upload restore runs without a recovery point"
}

// ownBackupRepo returns the Secret named by the server's
// spec.backupPolicy.repoRef when it exists and holds both repo and password.
// It returns "" when the server has no backup policy or the Secret is missing;
// when the Secret exists but lacks a key, ownIncomplete names it.
func (r *RestoreReconciler) ownBackupRepo(
	ctx context.Context, namespace string, gs *gameplanev1alpha1.GameServer,
) (string, string, error) {
	if gs == nil {
		return "", "", nil
	}
	if _, pinned := gs.Annotations[accessDestinationUID]; pinned {
		if gs.Spec.BackupPolicy == nil {
			return "", "", fmt.Errorf("missing target backup policy: %w", errRefNotOwned)
		}
		ok, err := readApprovedDestination(ctx, r.apiReader(), namespace, &gs.Spec.BackupPolicy.RepoRef, gs.Annotations)
		if err != nil {
			return "", "", err
		}
		if !ok {
			return "", "", fmt.Errorf("target backup repository approval changed: %w", errRefNotOwned)
		}
		return gs.Spec.BackupPolicy.RepoRef.Name, "", nil
	}
	if gs.Spec.BackupPolicy == nil || gs.Spec.BackupPolicy.RepoRef.Name == "" {
		return "", "", nil
	}
	name := gs.Spec.BackupPolicy.RepoRef.Name
	var secret corev1.Secret
	if err := r.apiReader().Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("get backup repository %s/%s: %w", namespace, name, err)
	}
	if secret.DeletionTimestamp != nil || len(missingRepoSecretKeys(&secret)) > 0 {
		return "", name, nil
	}
	return name, "", nil
}

// backupDestinationRepo returns the namespace's usable backup destination: the
// first, by name, Secret labelled gameplane.local/backup-destination=true that
// holds both repo and password. modpack backupFirst (modpackBackupRepo) uses
// the same label and order but does not skip incomplete Secrets. repo is ""
// with a nil error when there is none; incomplete then names the labelled
// Secrets that were skipped, sorted.
func (r *RestoreReconciler) backupDestinationRepo(ctx context.Context, namespace string) (string, []string, error) {
	var list corev1.SecretList
	if err := r.apiReader().List(ctx, &list, client.InNamespace(namespace),
		client.MatchingLabels{backupDestinationLabel: "true"}); err != nil {
		return "", nil, fmt.Errorf("list backup destinations in %s: %w", namespace, err)
	}
	var incomplete []string
	names := make([]string, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].DeletionTimestamp != nil {
			continue
		}
		if len(missingRepoSecretKeys(&list.Items[i])) == 0 {
			names = append(names, list.Items[i].Name)
		} else {
			incomplete = append(incomplete, list.Items[i].Name)
		}
	}
	if len(names) == 0 {
		sort.Strings(incomplete)
		return "", incomplete, nil
	}
	sort.Strings(names)
	return names[0], nil, nil
}

// restoreSourceOf copies from src what a restic Restore needs once its
// snapshot is pinned. It returns nil for a CSI source, whose snapshot is
// garbage-collected with the Backup, and for a source with no repository.
func restoreSourceOf(src *gameplanev1alpha1.Backup) *gameplanev1alpha1.RestoreSource {
	if src.Spec.Strategy == "volume-snapshot" || src.Spec.RepoRef == nil {
		return nil
	}
	return &gameplanev1alpha1.RestoreSource{
		BackupUID:       string(src.UID),
		RepoSecretName:  src.Spec.RepoRef.Name,
		VolumePolicy:    src.Spec.VolumePolicy,
		CaptureFormat:   src.Annotations[captureFormatAnnotation],
		CaptureManifest: src.Status.CaptureManifest.DeepCopy(),
	}
}

// restoreSourceFromStatus rebuilds, from status.source, the part of the source
// Backup a pinned restic restore reads. It returns nil when the Restore has no
// pinned copy (a CSI restore, or one pinned before status.source existed); the
// caller then reads the live Backup as before.
func restoreSourceFromStatus(rs *gameplanev1alpha1.Restore) *gameplanev1alpha1.Backup {
	s := rs.Status.Source
	if s == nil || rs.Spec.BackupRef == nil {
		return nil
	}
	src := &gameplanev1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: rs.Spec.BackupRef.Name, Namespace: rs.Namespace, UID: types.UID(s.BackupUID)},
		Spec: gameplanev1alpha1.BackupSpec{
			RepoRef:      &gameplanev1alpha1.SecretKeySelector{Name: s.RepoSecretName},
			Strategy:     "restic-snapshot",
			VolumePolicy: s.VolumePolicy,
		},
		Status: gameplanev1alpha1.BackupStatus{
			Phase:           gameplanev1alpha1.BackupPhaseSucceeded,
			SnapshotID:      rs.Status.SnapshotID,
			CaptureManifest: s.CaptureManifest.DeepCopy(),
		},
	}
	if s.CaptureFormat != "" {
		src.Annotations = map[string]string{captureFormatAnnotation: s.CaptureFormat}
	}
	if uid, pinned := rs.Annotations[sourceDestinationUID]; pinned {
		if src.Annotations == nil {
			src.Annotations = make(map[string]string)
		}
		src.Annotations[accessDestinationUID] = uid
	}
	return src
}
