package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Inline policies expose a subset of schedule options. Rebuild the entire
// specification so no unreviewed effect can survive a reconciliation.
func inlineScheduleSpec(gs *gp.GameServer) gp.BackupScheduleSpec {
	p := gs.Spec.BackupPolicy
	return gp.BackupScheduleSpec{
		ServerRef:   gp.LocalObjectRef{Name: gs.Name},
		PowerPolicy: p.PowerPolicy, VolumePolicy: p.VolumePolicy, Schedule: p.Schedule,
		RepoRef: &p.RepoRef, Retention: p.Retention, Suspend: p.Suspend,
		Strategy: "restic-snapshot", ConcurrencyPolicy: "Forbid", Quiesce: true,
	}
}

func controlledSchedule(s *gp.BackupSchedule, gs *gp.GameServer) bool {
	owner := metav1.GetControllerOf(s)
	return owner != nil && owner.Kind == "GameServer" && owner.APIVersion == gp.GroupVersion.String() &&
		owner.Name == gs.Name && gs.UID != "" && owner.UID == gs.UID && s.DeletionTimestamp == nil &&
		matchesAccessPin(s.Annotations, accessServerUID, gs)
}

func setInlineSchedule(s *gp.BackupSchedule, gs *gp.GameServer) error {
	if gs.UID == "" || gs.DeletionTimestamp != nil || ((s.UID != "" || s.ResourceVersion != "") && !controlledSchedule(s, gs)) {
		return fmt.Errorf("cannot manage BackupSchedule %q without the current GameServer controller", s.Name)
	}
	uid, pinned := gs.Annotations[accessDestinationUID]
	if _, prior := s.Annotations[accessDestinationUID]; uid == "" && (prior || pinned) {
		return fmt.Errorf("cannot drop the approved destination of BackupSchedule %q", s.Name)
	}
	if s.Annotations == nil {
		s.Annotations = make(map[string]string)
	}
	s.Annotations[accessServerUID] = string(gs.UID)
	if pinned {
		s.Annotations[accessDestinationUID] = uid
	}
	s.Spec = inlineScheduleSpec(gs)
	return nil
}

// A stale watch must not allow the old policy to run while the GameServer
// controller is still processing a pause, removal or change of destination.
func currentSchedule(s *gp.BackupSchedule, gs *gp.GameServer) bool {
	if gs.DeletionTimestamp != nil || s.DeletionTimestamp != nil || !matchesAccessPin(s.Annotations, accessServerUID, gs) {
		return false
	}
	owner := metav1.GetControllerOf(s)
	if owner == nil || owner.Kind != "GameServer" {
		return true
	}
	if !controlledSchedule(s, gs) {
		return false
	}
	_, pinned := s.Annotations[accessServerUID]
	dest, approved := gs.Annotations[accessDestinationUID]
	actual, provided := s.Annotations[accessDestinationUID]
	if approved != provided || actual != dest || approved && (!pinned || dest == "") {
		return false
	}
	// Older, unpinned schedules still use immutable controller provenance.
	return !pinned || gs.Spec.BackupPolicy != nil && s.Name == gs.Name+"-auto" && apiequality.Semantic.DeepEqual(s.Spec, inlineScheduleSpec(gs))
}

func (r *BackupScheduleReconciler) scheduleReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func approvedDestination(annotations map[string]string, s *corev1.Secret) bool {
	_, pinned := annotations[accessDestinationUID]
	return s.DeletionTimestamp == nil && (!pinned || matchesAccessPin(annotations, accessDestinationUID, s) && s.Labels[backupDestinationLabel] == "true")
}

func readApprovedDestination(ctx context.Context, reader client.Reader, namespace string, ref *gp.SecretKeySelector, annotations map[string]string) (bool, error) {
	if ref == nil || ref.Name == "" || annotations[accessDestinationUID] == "" {
		return false, nil
	}
	var secret corev1.Secret
	err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, &secret)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read approved backup destination: %w", err)
	}
	return approvedDestination(annotations, &secret) && len(missingRepoSecretKeys(&secret)) == 0, nil
}

func (r *BackupScheduleReconciler) scheduleDestination(ctx context.Context, s *gp.BackupSchedule) (bool, error) {
	_, pinned := s.Annotations[accessDestinationUID]
	if s.Spec.Strategy == "volume-snapshot" {
		return !pinned && s.Spec.RepoRef == nil, nil
	}
	if !pinned {
		// GitOps can supply its own repository without a panel destination.
		// Never accept an incomplete, standalone API admission.
		_, scoped := s.Annotations[accessServerUID]
		owner := metav1.GetControllerOf(s)
		return !scoped || owner != nil && owner.Kind == "GameServer", nil
	}
	return readApprovedDestination(ctx, r.scheduleReader(), s.Namespace, s.Spec.RepoRef, s.Annotations)
}

// Retention and Replace must act on the exact Backup we inspected. A
// completed job or a new object reusing its name requires a fresh decision.
func deleteScheduledBackup(ctx context.Context, c client.Client, b *gp.Backup) error {
	if b.UID == "" {
		return fmt.Errorf("cannot delete Backup %q without a UID", b.Name)
	}
	p := client.Preconditions{UID: &b.UID}
	if b.ResourceVersion != "" {
		p.ResourceVersion = &b.ResourceVersion
	}
	if err := c.Delete(ctx, b, p); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete scheduled backup %s: %w", b.Name, err)
	}
	return nil
}
