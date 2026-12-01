//go:build envtest

package controller

import (
	"context"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// withRecoveryPointRestoreReconciler is withRestoreReconciler with the
// pre-restore recovery point switched on, as cmd/main.go runs it by default.
func withRecoveryPointRestoreReconciler() setupReconciler {
	return func(mgr manager.Manager) error {
		return (&RestoreReconciler{
			Client:                  mgr.GetClient(),
			APIReader:               mgr.GetAPIReader(),
			Scheme:                  mgr.GetScheme(),
			PreRestoreRecoveryPoint: true,
		}).SetupWithManager(mgr)
	}
}

// withRecoveryPointUploadReconciler is withRestoreUploadReconciler with the
// pre-restore recovery point switched on.
func withRecoveryPointUploadReconciler(t *testing.T, ns string) setupReconciler {
	t.Helper()
	seedAgentCA(t, ns, "agent-ca")
	return func(mgr manager.Manager) error {
		return (&RestoreReconciler{
			Client:                    mgr.GetClient(),
			APIReader:                 mgr.GetAPIReader(),
			Scheme:                    mgr.GetScheme(),
			UploadStagingStorageClass: "standard",
			AgentImage:                "ghcr.io/gameplanepanel/gameplane/agent:test",
			AgentCASecretName:         "agent-ca",
			AgentCASecretNamespace:    ns,
			PreRestoreRecoveryPoint:   true,
		}).SetupWithManager(mgr)
	}
}

// rpeFinishRecoveryPoint models the recovery-point worker Pod with its
// termination message, then the Job completing.
func rpeFinishRecoveryPoint(t *testing.T, ns, jobName, snapshotID string) {
	t.Helper()
	ctx := context.Background()
	job, ok := getJob(t, ns, jobName)
	if !ok {
		t.Fatalf("recovery point Job %s not found", jobName)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: jobName + "-abcde", Namespace: ns,
			Labels:          map[string]string{restoreRecoveryPointLabel: "true"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID, Controller: ownerBoolPtr(true)}},
		},
		Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "restic", Image: "restic/restic"}}},
	}
	if err := k8sClient.Create(ctx, pod); err != nil {
		t.Fatalf("create worker pod: %v", err)
	}
	pod.Status.Phase = corev1.PodSucceeded
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "restic", Image: "restic/restic", ImageID: "restic/restic",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: snapshotID}},
	}}
	if err := k8sClient.Status().Update(ctx, pod); err != nil {
		t.Fatalf("update worker pod status: %v", err)
	}
	patchJobStatus(t, ns, jobName, func(s *batchv1.JobStatus) {
		now := metav1.Now()
		s.Succeeded = 1
		s.StartTime = &now
		s.CompletionTime = &now
	})
}

// rpeRequireSuspendedCleanup asserts the recovery point's cleanup Job exists,
// is suspended and is owned by nothing.
func rpeRequireSuspendedCleanup(t *testing.T, ns string, rs *gameplanev1alpha1.Restore) {
	t.Helper()
	job, ok := getJob(t, ns, "recovery-point-forget-"+string(rs.UID))
	if !ok {
		t.Fatal("no cleanup Job for the recovery point")
	}
	if job.Spec.Suspend == nil || !*job.Spec.Suspend || len(job.OwnerReferences) != 0 {
		t.Fatalf("cleanup Job must be suspended and unowned: suspend=%v owners=%v", job.Spec.Suspend, job.OwnerReferences)
	}
}

// rpeConfirmUpload drives an upload restore to the copy stage: receiver
// finished with a Gameplane archive, user confirmed, server suspended and stopped.
func rpeConfirmUpload(t *testing.T, ns, name string) {
	t.Helper()
	ctx := context.Background()
	if err := k8sClient.Create(ctx, buildUploadRestore(ns, name, "")); err != nil {
		t.Fatalf("create restore: %v", err)
	}
	eventually(t, func() (bool, string) {
		_, err := getPodIfPresent(ns, name+"-receive")
		return err == nil, "waiting for receiver pod"
	})
	finishWorkerPod(t, ns, name+"-receive", corev1.PodSucceeded, workerSummary(t, "gameplane", "minecraft", "primary"))
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, name)
		return r.Status.Phase == gameplanev1alpha1.RestorePhaseAwaitingConfirmation, describeRestoreStatus(r)
	})
	r := getRestore(t, ns, name)
	r.Spec.Upload.Confirmed = true
	if err := k8sClient.Update(ctx, r); err != nil {
		t.Fatalf("confirm restore: %v", err)
	}
	eventually(t, func() (bool, string) {
		return getGameServer(t, ns, "smp").Spec.Suspend, "waiting for spec.suspend"
	})
	markGameServerPhase(t, ns, "smp", gameplanev1alpha1.GameServerPhaseSuspended)
	createStoppedRestoreStatefulSet(t, ns, "smp")
}

// TestRestore_RecoveryPointPrecedesRestoreJob proves, against a real API server
// and the regenerated CRD: status.source is persisted when the snapshot is
// pinned; the restore Job does not exist until the recovery point Job
// succeeded; the recovery point's snapshot ID is persisted in
// status.preRestoreSnapshot before the restore Job is created; and its
// suspended, unowned cleanup Job exists.
func TestRestore_RecoveryPointPrecedesRestoreJob(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRecoveryPointRestoreReconciler())

	if err := k8sClient.Create(context.Background(), buildResticRepoSecret(ns, "repo")); err != nil {
		t.Fatalf("create secret: %v", err)
	}
	if err := k8sClient.Create(context.Background(), buildGameServer(ns, "smp", "minecraft")); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	if err := k8sClient.Create(context.Background(), buildBackup(ns, "smp-001", "smp", "repo")); err != nil {
		t.Fatalf("create backup: %v", err)
	}
	if err := k8sClient.Create(context.Background(), buildRestore(ns, "rs-1", "smp-001", "smp")); err != nil {
		t.Fatalf("create restore: %v", err)
	}
	markBackupSucceeded(t, ns, "smp-001", "snap-1", "")

	// The pin copies the repository reference into status.source.
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-1")
		if r.Status.Source == nil || r.Status.Source.RepoSecretName != "repo" {
			return false, "status.source not persisted: " + describeRestoreStatus(r)
		}
		return true, ""
	})

	eventually(t, func() (bool, string) {
		return getGameServer(t, ns, "smp").Spec.Suspend, "waiting for spec.suspend"
	})
	markGameServerPhase(t, ns, "smp", gameplanev1alpha1.GameServerPhaseSuspended)
	createStoppedRestoreStatefulSet(t, ns, "smp")

	// The recovery point Job comes first and the restore Job stays absent.
	eventually(t, func() (bool, string) {
		_, ok := getJob(t, ns, "recovery-point-rs-1")
		return ok, "waiting for recovery point Job"
	})
	consistently(t, time.Second, func() (bool, string) {
		if _, ok := getJob(t, ns, "restore-rs-1"); ok {
			return false, "restore Job created before the recovery point succeeded"
		}
		if r := getRestore(t, ns, "rs-1"); r.Status.PreRestoreSnapshot != nil {
			return false, "recovery point recorded before its Job succeeded"
		}
		return true, ""
	})

	rpeFinishRecoveryPoint(t, ns, "recovery-point-rs-1", "cafe0123")

	eventually(t, func() (bool, string) {
		if _, ok := getJob(t, ns, "restore-rs-1"); !ok {
			return false, "restore Job not yet created"
		}
		r := getRestore(t, ns, "rs-1")
		p := r.Status.PreRestoreSnapshot
		if p == nil || p.SnapshotID != "cafe0123" || p.RepoSecretName != "repo" {
			return false, "recovery point not recorded: " + describeRestoreStatus(r)
		}
		return true, ""
	})
	rpeRequireSuspendedCleanup(t, ns, getRestore(t, ns, "rs-1"))
}

// TestRestoreUpload_RecoveryPointWithDestination proves that an upload restore
// in a namespace with a backup destination takes a recovery point into that
// destination before the copy Pod exists, and records it.
func TestRestoreUpload_RecoveryPointWithDestination(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRecoveryPointUploadReconciler(t, ns))
	bootstrapUploadFixtures(t, ns)
	dest := buildResticRepoSecret(ns, "dest")
	dest.Labels = map[string]string{backupDestinationLabel: "true"}
	if err := k8sClient.Create(context.Background(), dest); err != nil {
		t.Fatalf("create destination: %v", err)
	}

	rpeConfirmUpload(t, ns, "rs-up")

	eventually(t, func() (bool, string) {
		_, ok := getJob(t, ns, "recovery-point-rs-up")
		return ok, "waiting for recovery point Job"
	})
	job, _ := getJob(t, ns, "recovery-point-rs-up")
	if job.Annotations[recoveryPointRepoAnnotation] != "dest" {
		t.Fatalf("recovery point goes to %q, want the destination %q", job.Annotations[recoveryPointRepoAnnotation], "dest")
	}
	var readOnlyData bool
	for _, v := range job.Spec.Template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "smp-data" && v.PersistentVolumeClaim.ReadOnly {
			readOnlyData = true
		}
	}
	if !readOnlyData {
		t.Fatalf("recovery point must mount smp-data read-only: %+v", job.Spec.Template.Spec.Volumes)
	}
	consistently(t, time.Second, func() (bool, string) {
		if _, err := getPodIfPresent(ns, "rs-up-copy"); err == nil {
			return false, "copy Pod created before the recovery point succeeded"
		}
		return true, ""
	})

	rpeFinishRecoveryPoint(t, ns, "recovery-point-rs-up", "beef4567")

	eventually(t, func() (bool, string) {
		if _, err := getPodIfPresent(ns, "rs-up-copy"); err != nil {
			return false, "copy Pod not yet created"
		}
		r := getRestore(t, ns, "rs-up")
		p := r.Status.PreRestoreSnapshot
		if p == nil || p.SnapshotID != "beef4567" || p.RepoSecretName != "dest" {
			return false, "recovery point not recorded: " + describeRestoreStatus(r)
		}
		return true, ""
	})
	rpeRequireSuspendedCleanup(t, ns, getRestore(t, ns, "rs-up"))
}

// TestRestoreUpload_NoDestinationRunsWithoutRecoveryPoint proves that an upload
// restore in a namespace without a backup destination proceeds to the copy as
// before, takes no recovery point, and says so in its RecoveryPoint condition.
func TestRestoreUpload_NoDestinationRunsWithoutRecoveryPoint(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRecoveryPointUploadReconciler(t, ns))
	bootstrapUploadFixtures(t, ns)

	rpeConfirmUpload(t, ns, "rs-nodest")

	eventually(t, func() (bool, string) {
		_, err := getPodIfPresent(ns, "rs-nodest-copy")
		return err == nil, "waiting for copy pod"
	})
	if _, ok := getJob(t, ns, "recovery-point-rs-nodest"); ok {
		t.Fatal("recovery point Job created without a backup destination")
	}
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-nodest")
		if r.Status.PreRestoreSnapshot != nil {
			return false, "recovery point recorded without a destination"
		}
		cond := meta.FindStatusCondition(r.Status.Conditions, recoveryPointCondition)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "NoBackupDestination" {
			return false, "RecoveryPoint condition not False/NoBackupDestination: " + describeRestoreStatus(r)
		}
		return true, ""
	})
}
