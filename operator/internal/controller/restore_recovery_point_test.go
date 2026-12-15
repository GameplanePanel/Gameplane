package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// The fixture's Restore is "first" (UID restore-first) against server "server"
// with source Backup "backup" (repo Secret "repo"). Its recovery-point Job is
// therefore recovery-point-first, its restore Job restore-first and its
// cleanup Job recovery-point-forget-restore-first.
const (
	rpRestoreName  = "first"
	rpJobName      = "recovery-point-first"
	rpRestoreJob   = "restore-first"
	rpCleanupJob   = "recovery-point-forget-restore-first"
	rpSnapshotID   = "deadbeef01"
	rpMaxPassCount = 40
)

func rpFixture(t *testing.T) *RestoreReconciler {
	t.Helper()
	r, _, _ := restoreLifecycleFixture(t)
	r.PreRestoreRecoveryPoint = true
	return r
}

func rpGetJob(t *testing.T, r *RestoreReconciler, name string) (*batchv1.Job, bool) {
	t.Helper()
	job := &batchv1.Job{}
	err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: name}, job)
	if apierrors.IsNotFound(err) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return job, true
}

func rpGetRestore(t *testing.T, r *RestoreReconciler) *gameplanev1alpha1.Restore {
	t.Helper()
	rs := &gameplanev1alpha1.Restore{}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: rpRestoreName}, rs); err != nil {
		t.Fatal(err)
	}
	return rs
}

// rpPassesUntil reconciles the Restore one pass at a time until cond holds.
func rpPassesUntil(t *testing.T, r *RestoreReconciler, cond func() bool) {
	t.Helper()
	for range rpMaxPassCount {
		lifecyclePasses(t, r, rpRestoreName, 1)
		if cond() {
			return
		}
	}
	t.Fatalf("condition not reached after %d reconcile passes", rpMaxPassCount)
}

func rpWaitForRecoveryJob(t *testing.T, r *RestoreReconciler) *batchv1.Job {
	t.Helper()
	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpJobName); return ok })
	job, _ := rpGetJob(t, r, rpJobName)
	return job
}

// rpFinishRecoveryJob marks the recovery-point Job Succeeded and creates the
// worker Pod whose termination message carries the snapshot ID, as the Job
// controller and kubelet would.
func rpFinishRecoveryJob(t *testing.T, r *RestoreReconciler, job *batchv1.Job, message string) {
	t.Helper()
	// The fake client does not assign Kubernetes UIDs automatically.
	if job.UID == "" {
		job.UID = "current-worker"
		if err := r.Update(t.Context(), job); err != nil {
			t.Fatal(err)
		}
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "recovery-point-first-abcde", Namespace: "ns",
			Labels:          map[string]string{restoreRecoveryPointLabel: "true", restoreUIDLabel: "restore-first"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID, Controller: ownerBoolPtr(true)}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "restic",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: message}},
			}},
		},
	}
	if err := r.Create(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	job.Status.Succeeded = 1
	if err := r.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
}

func rpFailJob(t *testing.T, r *RestoreReconciler, job *batchv1.Job) {
	t.Helper()
	job.Status.Failed = 1
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}}
	if err := r.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
}

func rpEnv(c corev1.Container, name string) (corev1.EnvVar, bool) {
	for _, env := range c.Env {
		if env.Name == name {
			return env, true
		}
	}
	return corev1.EnvVar{}, false
}

// Proves: the restore Job is not created until the recovery point succeeded,
// and the recovery point Job is a read-only, tagged restic backup owned by the
// Restore that names its repository.
func TestRestoreRecoveryPoint_RestoreJobWaitsForRecoveryPoint(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)

	lifecyclePasses(t, r, rpRestoreName, 10)
	if _, ok := rpGetJob(t, r, rpRestoreJob); ok {
		t.Fatal("restore Job created while the recovery point had not succeeded")
	}
	rs := rpGetRestore(t, r)
	if rs.Status.Phase != gameplanev1alpha1.RestorePhaseSuspending || rs.Status.PreRestoreSnapshot != nil {
		t.Fatalf("restore advanced without a recovery point: phase=%s snapshot=%v", rs.Status.Phase, rs.Status.PreRestoreSnapshot)
	}

	if !metav1.IsControlledBy(job, rs) {
		t.Fatal("recovery point Job is not controlled by the Restore")
	}
	if job.Annotations[recoveryPointRepoAnnotation] != "repo" {
		t.Fatalf("recovery point Job repository annotation = %q, want %q", job.Annotations[recoveryPointRepoAnnotation], "repo")
	}
	spec := job.Spec.Template.Spec
	if len(spec.Volumes) == 0 || spec.Volumes[0].PersistentVolumeClaim == nil || !spec.Volumes[0].PersistentVolumeClaim.ReadOnly {
		t.Fatalf("recovery point must mount the data volume read-only: %+v", spec.Volumes)
	}
	args := strings.Join(spec.Containers[0].Args, " ")
	for _, want := range []string{"backup /data", recoveryPointTag, "restore-uid-restore-first", "--host gameplane-server-uid"} {
		if !strings.Contains(args, want) {
			t.Fatalf("recovery point args lack %q: %s", want, args)
		}
	}
	if _, ok := rpGetJob(t, r, rpCleanupJob); ok {
		t.Fatal("cleanup Job created before the recovery point succeeded")
	}
}

// Proves: the recovery point's snapshot ID is recorded in Restore.status, with
// the RecoveryPoint condition, and the restore Job is created only afterwards.
func TestRestoreRecoveryPoint_RecordsSnapshotIDThenStartsRestore(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)
	rpFinishRecoveryJob(t, r, job, rpSnapshotID+"\n")

	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpRestoreJob); return ok })

	rs := rpGetRestore(t, r)
	got := rs.Status.PreRestoreSnapshot
	if got == nil || got.SnapshotID != rpSnapshotID || got.RepoSecretName != "repo" || got.TakenAt == nil {
		t.Fatalf("recovery point not recorded in status: %+v", got)
	}
	if rs.Status.Phase != gameplanev1alpha1.RestorePhaseRunning {
		t.Fatalf("phase = %s, want Running", rs.Status.Phase)
	}
	cond := meta.FindStatusCondition(rs.Status.Conditions, recoveryPointCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "Taken" {
		t.Fatalf("RecoveryPoint condition = %+v, want True/Taken", cond)
	}
}

// Proves: a recovery point gets a suspended forget Job that no Restore owns,
// so it is removed later even if its Restore is deleted first.
func TestRestoreRecoveryPoint_SuccessCreatesSuspendedCleanupJob(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)
	rpFinishRecoveryJob(t, r, job, rpSnapshotID)
	rpPassesUntil(t, r, func() bool { return rpGetRestore(t, r).Status.PreRestoreSnapshot != nil })

	cleanup, ok := rpGetJob(t, r, rpCleanupJob)
	if !ok {
		t.Fatal("no cleanup Job for the recovery point")
	}
	if cleanup.Spec.Suspend == nil || !*cleanup.Spec.Suspend {
		t.Fatal("cleanup Job must be created suspended")
	}
	if len(cleanup.OwnerReferences) != 0 {
		t.Fatalf("cleanup Job must not be owned (it must outlive the Restore): %+v", cleanup.OwnerReferences)
	}
	if cleanup.Labels[recoveryPointCleanupLabel] != "true" {
		t.Fatalf("cleanup Job labels = %v", cleanup.Labels)
	}
	if cleanup.Annotations[recoveryPointRestoreNameAnnotation] != rpRestoreName ||
		cleanup.Annotations[recoveryPointRestoreUIDAnnotation] != "restore-first" {
		t.Fatalf("cleanup Job does not name its Restore: %v", cleanup.Annotations)
	}
	if _, err := time.Parse(time.RFC3339, cleanup.Annotations[recoveryPointTakenAtAnnotation]); err != nil {
		t.Fatalf("cleanup Job taken-at annotation unreadable: %v", err)
	}
	if cleanup.Spec.Template.Labels[backupRestoreJobLabel] != backupRestoreJobValue {
		t.Fatal("cleanup Pod lacks the label the backup egress policy selects")
	}
	worker := cleanup.Spec.Template.Spec.Containers[0]
	id, ok := rpEnv(worker, forgetSnapshotIDEnv)
	if !ok || id.Value != rpSnapshotID {
		t.Fatalf("cleanup Job forgets %q, want %q", id.Value, rpSnapshotID)
	}
	repo, ok := rpEnv(worker, "RESTIC_REPOSITORY")
	if !ok || repo.ValueFrom == nil || repo.ValueFrom.SecretKeyRef == nil || repo.ValueFrom.SecretKeyRef.Name != "repo" {
		t.Fatalf("cleanup Job repository = %+v, want Secret %q", repo, "repo")
	}
}

// Proves: a failed recovery point fails the Restore without ever creating a
// restore Job, the message says nothing was changed, and the server stays suspended.
func TestRestoreRecoveryPoint_FailureFailsRestoreWithoutRestoreJob(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)
	rpFailJob(t, r, job)

	rpPassesUntil(t, r, func() bool {
		return rpGetRestore(t, r).Status.Phase == gameplanev1alpha1.RestorePhaseFailed
	})

	rs := rpGetRestore(t, r)
	if !strings.Contains(rs.Status.Message, "recovery point") || !strings.Contains(rs.Status.Message, "no data was changed") {
		t.Fatalf("message does not explain the recovery point failure: %q", rs.Status.Message)
	}
	if strings.Contains(rs.Status.Message, "restore job reported Failed") ||
		!strings.Contains(rs.Status.Message, "recovery point Job reported Failed") {
		t.Fatalf("message must blame the recovery point Job, not the restore Job: %q", rs.Status.Message)
	}
	if rs.Status.PreRestoreSnapshot != nil {
		t.Fatalf("a failed recovery point must not be recorded: %+v", rs.Status.PreRestoreSnapshot)
	}
	lifecyclePasses(t, r, rpRestoreName, 5)
	if _, ok := rpGetJob(t, r, rpRestoreJob); ok {
		t.Fatal("restore Job created after the recovery point failed")
	}
	if _, ok := rpGetJob(t, r, rpCleanupJob); ok {
		t.Fatal("cleanup Job created for a recovery point that failed")
	}
	if !lifecycleServer(t, r).Spec.Suspend {
		t.Fatal("server resumed after a failed recovery point")
	}
}

// Proves: a Job that succeeded but reported no usable snapshot ID is treated as
// a failed recovery point, never as permission to start writing.
func TestRestoreRecoveryPoint_MissingSnapshotIDFailsRestore(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)
	rpFinishRecoveryJob(t, r, job, "not a snapshot id")

	rpPassesUntil(t, r, func() bool {
		return rpGetRestore(t, r).Status.Phase == gameplanev1alpha1.RestorePhaseFailed
	})
	if _, ok := rpGetJob(t, r, rpRestoreJob); ok {
		t.Fatal("restore Job created without a recorded recovery point")
	}
}

// Proves: when the restore Job itself fails, the failure message names the
// recovery point's snapshot ID and repository Secret.
func TestRestoreRecoveryPoint_RestoreFailureNamesRecoveryPoint(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)
	rpFinishRecoveryJob(t, r, job, rpSnapshotID)
	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpRestoreJob); return ok })

	restoreJob, _ := rpGetJob(t, r, rpRestoreJob)
	rpFailJob(t, r, restoreJob)
	rpPassesUntil(t, r, func() bool {
		return rpGetRestore(t, r).Status.Phase == gameplanev1alpha1.RestorePhaseFailed
	})

	msg := rpGetRestore(t, r).Status.Message
	for _, want := range []string{rpSnapshotID, `"repo"`, "recovery point"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("failure message lacks %q: %s", want, msg)
		}
	}
	if !lifecycleServer(t, r).Spec.Suspend {
		t.Fatal("server resumed after a failed restore")
	}
}

// Proves: with the setting switched off (backups.preRestoreRecoveryPoint.enabled
// false), the earlier flow is unchanged: no recovery-point Job, no cleanup Job,
// nothing recorded, and the restore Job is created as before.
func TestRestoreRecoveryPoint_SwitchedOffKeepsEarlierFlow(t *testing.T) {
	r, _, _ := restoreLifecycleFixture(t)
	r.PreRestoreRecoveryPoint = false
	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpRestoreJob); return ok })

	if _, ok := rpGetJob(t, r, rpJobName); ok {
		t.Fatal("recovery point taken although switched off")
	}
	if _, ok := rpGetJob(t, r, rpCleanupJob); ok {
		t.Fatal("cleanup Job created although switched off")
	}
	rs := rpGetRestore(t, r)
	if rs.Status.PreRestoreSnapshot != nil {
		t.Fatalf("recovery point recorded although switched off: %+v", rs.Status.PreRestoreSnapshot)
	}
	if meta.FindStatusCondition(rs.Status.Conditions, recoveryPointCondition) != nil {
		t.Fatal("RecoveryPoint condition set although switched off")
	}
	if rs.Status.Phase != gameplanev1alpha1.RestorePhaseRunning {
		t.Fatalf("phase = %s, want Running", rs.Status.Phase)
	}
}

// Proves: a Restore that was already Running when the operator was upgraded
// keeps the earlier flow and never takes a recovery point.
func TestRestoreRecoveryPoint_NotTakenWhenAlreadyRunning(t *testing.T) {
	r := rpFixture(t)
	rs := rpGetRestore(t, r)
	rs.Status.Phase = gameplanev1alpha1.RestorePhaseRunning
	if err := r.Status().Update(context.Background(), rs); err != nil {
		t.Fatal(err)
	}
	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpRestoreJob); return ok })
	if _, ok := rpGetJob(t, r, rpJobName); ok {
		t.Fatal("a Running restore took a recovery point after the upgrade")
	}
	if rpGetRestore(t, r).Status.PreRestoreSnapshot != nil {
		t.Fatal("a Running restore recorded a recovery point")
	}
}

// Proves: only a Pod controlled by this restore's recovery-point Job can
// supply the snapshot ID; a Pod of another Job is never trusted.
func TestRestoreRecoveryPoint_IgnoresForeignPods(t *testing.T) {
	r := rpFixture(t)
	job := rpWaitForRecoveryJob(t, r)
	foreign := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "foreign", Namespace: "ns",
			Labels:          map[string]string{restoreRecoveryPointLabel: "true"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: "recovery-point-other", UID: "other", Controller: ownerBoolPtr(true)}},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "restic",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: "abcdef0123"}},
		}}},
	}
	if err := r.Create(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := r.recoveryPointSnapshotID(context.Background(), job); err == nil {
		t.Fatal("snapshot ID accepted from a Pod of another Job")
	}
	// An earlier Job with the same name must not supply this run's receipt.
	job.UID = "current"
	foreign.Name = "prior"
	foreign.ResourceVersion = ""
	foreign.OwnerReferences[0].Name = job.Name
	foreign.Status.Phase = corev1.PodSucceeded
	if err := r.Create(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := r.recoveryPointSnapshotID(t.Context(), job); err == nil {
		t.Fatal("snapshot ID accepted from an earlier Job with the same name")
	}
}

// Proves: an upload restore writes its recovery point to the server's own
// backup repository (spec.backupPolicy.repoRef) when that Secret holds repo and
// password; otherwise it looks among the Secrets labelled as backup
// destinations (the label and order modpack backupFirst uses) and takes the
// first, by name, that holds both. Without either it gets none, and the reason
// names the Secrets that lack a key.
func TestRestoreRecoveryPoint_UploadDestinationChoice(t *testing.T) {
	dest := func(name string, labelled, complete bool) *corev1.Secret {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}, Data: map[string][]byte{"repo": []byte("s3:x")}}
		if complete {
			s.Data["password"] = []byte("p")
		}
		if labelled {
			s.Labels = map[string]string{backupDestinationLabel: "true"}
		}
		return s
	}
	volumes := []uploadVolume{{LogicalName: "primary", ClaimName: "server-data"}}
	withOwnRepo := func(gs *gameplanev1alpha1.GameServer, name string) *gameplanev1alpha1.GameServer {
		own := gs.DeepCopy()
		own.Spec.BackupPolicy = &gameplanev1alpha1.InlineBackupPolicy{
			Schedule: "0 3 * * *",
			RepoRef:  gameplanev1alpha1.SecretKeySelector{Name: name, Key: "repo"},
		}
		return own
	}

	t.Run("none", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("unlabelled", false, true), dest("incomplete", true, false))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", gs, volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "" || want.SkipReason != "NoBackupDestination" {
			t.Fatalf("got %+v, want no repository and reason NoBackupDestination", want)
		}
		// The labelled Secret without a password is named, not skipped silently.
		if !strings.Contains(want.SkipMessage, "incomplete") || strings.Contains(want.SkipMessage, "unlabelled") {
			t.Fatalf("skip message must name the incomplete destination only: %q", want.SkipMessage)
		}
	})
	t.Run("no-labelled-secret", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("unlabelled", false, true))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", gs, volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "" || !strings.Contains(want.SkipMessage, "no backup destination") {
			t.Fatalf("got %+v, want no repository and the no-destination message", want)
		}
	})
	t.Run("first-usable-by-name", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("b-dest", true, true), dest("a-dest", true, true), dest("0-broken", true, false))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", gs, volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "a-dest" {
			t.Fatalf("repository = %q, want %q", want.RepoSecretName, "a-dest")
		}
		if len(want.Volumes) != 1 || want.Volumes[0].ClaimName != "server-data" || want.Volumes[0].SnapshotRoot != "/volumes/primary" || !want.Volumes[0].Included {
			t.Fatalf("captured volumes = %+v", want.Volumes)
		}
	})
	t.Run("own-repo-preferred-over-destination", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("a-dest", true, true), dest("own-repo", false, true))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", withOwnRepo(gs, "own-repo"), volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "own-repo" {
			t.Fatalf("repository = %q, want the server's own %q over the destination", want.RepoSecretName, "own-repo")
		}
		if len(want.Volumes) != 1 || want.Volumes[0].SnapshotRoot != "/volumes/primary" {
			t.Fatalf("captured volumes = %+v", want.Volumes)
		}
	})
	t.Run("own-repo-incomplete-falls-back-to-destination", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("a-dest", true, true), dest("own-repo", false, false))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", withOwnRepo(gs, "own-repo"), volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "a-dest" {
			t.Fatalf("repository = %q, want the destination %q when the server's own Secret lacks a key", want.RepoSecretName, "a-dest")
		}
	})
	t.Run("own-repo-missing-falls-back-to-destination", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("a-dest", true, true))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", withOwnRepo(gs, "gone"), volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "a-dest" {
			t.Fatalf("repository = %q, want the destination %q when the server's own Secret is missing", want.RepoSecretName, "a-dest")
		}
	})
	t.Run("own-repo-incomplete-and-no-destination-is-named", func(t *testing.T) {
		r, gs, _ := restoreLifecycleFixture(t, dest("own-repo", false, false))
		want, err := r.uploadRecoveryPointSource(context.Background(), "ns", withOwnRepo(gs, "own-repo"), volumes)
		if err != nil {
			t.Fatal(err)
		}
		if want.RepoSecretName != "" || want.SkipReason != "NoBackupDestination" || !strings.Contains(want.SkipMessage, "own-repo") {
			t.Fatalf("got %+v, want no repository and a message naming the incomplete own repository", want)
		}
	})
}
