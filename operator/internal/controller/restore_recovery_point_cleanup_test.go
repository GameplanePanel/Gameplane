package controller

import (
	"context"
	"strconv"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const rpcSnapshotID = "cafe0123"

// rpcClient is a fake client holding objs, with Job and Restore status subresources.
func rpcClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, batchv1.AddToScheme, gameplanev1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&batchv1.Job{}, &gameplanev1alpha1.Restore{}).Build()
}

// rpcRestore is the Restore a recovery point belongs to. It is never stored
// unless a test adds it, which models a Restore deleted before the cleanup.
func rpcRestore(name string, uid types.UID) *gameplanev1alpha1.Restore {
	return &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", UID: uid}}
}

// rpcCleanupJob builds the suspended cleanup Job exactly as the restore
// reconciler does, for a recovery point taken at takenAt.
func rpcCleanupJob(t *testing.T, cl client.Client, rs *gameplanev1alpha1.Restore, takenAt time.Time) *batchv1.Job {
	t.Helper()
	creator := &RestoreReconciler{Client: cl}
	if err := creator.ensureRecoveryPointCleanupJob(context.Background(), rs, rpcSnapshotID, "repo", nil, takenAt); err != nil {
		t.Fatal(err)
	}
	return rpcGetJob(t, cl, recoveryPointCleanupJobName(rs))
}

func rpcGetJob(t *testing.T, cl client.Client, name string) *batchv1.Job {
	t.Helper()
	job := &batchv1.Job{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: name}, job); err != nil {
		t.Fatal(err)
	}
	return job
}

func rpcReconcile(t *testing.T, r *RecoveryPointCleanupReconciler, name string) ctrl.Result {
	t.Helper()
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: name}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func rpcSuspended(job *batchv1.Job) bool {
	return job.Spec.Suspend != nil && *job.Spec.Suspend
}

// Proves: a recovery point older than keepDays is forgotten (its cleanup Job
// is started), even though its Restore no longer exists.
func TestRecoveryPointCleanup_ForgetsPointOlderThanKeepDays(t *testing.T) {
	cl := rpcClient(t)
	job := rpcCleanupJob(t, cl, rpcRestore("deleted", "uid-deleted"), time.Now().Add(-8*24*time.Hour))
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	rpcReconcile(t, r, job.Name)

	if rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("recovery point older than keepDays was not forgotten")
	}
}

// Proves: a recovery point younger than keepDays is kept, and the reconciler
// comes back when it expires.
func TestRecoveryPointCleanup_KeepsPointYoungerThanKeepDays(t *testing.T) {
	cl := rpcClient(t)
	job := rpcCleanupJob(t, cl, rpcRestore("young", "uid-young"), time.Now().Add(-24*time.Hour))
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	res := rpcReconcile(t, r, job.Name)

	if !rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("recovery point younger than keepDays was forgotten")
	}
	if res.RequeueAfter <= 5*24*time.Hour || res.RequeueAfter > 6*24*time.Hour+time.Minute {
		t.Fatalf("requeue after %s, want about 6 days (until the point expires)", res.RequeueAfter)
	}
}

// Proves: one pass over several recovery points forgets only the old ones.
func TestRecoveryPointCleanup_OldForgottenYoungKept(t *testing.T) {
	cl := rpcClient(t)
	old := rpcCleanupJob(t, cl, rpcRestore("old", "uid-old"), time.Now().Add(-30*24*time.Hour))
	young := rpcCleanupJob(t, cl, rpcRestore("young", "uid-young"), time.Now().Add(-6*24*time.Hour))
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	rpcReconcile(t, r, old.Name)
	rpcReconcile(t, r, young.Name)

	if rpcSuspended(rpcGetJob(t, cl, old.Name)) {
		t.Fatal("30-day-old recovery point was kept")
	}
	if !rpcSuspended(rpcGetJob(t, cl, young.Name)) {
		t.Fatal("6-day-old recovery point was forgotten with keepDays 7")
	}
}

// Proves: keepDays 0 keeps every recovery point, however old.
func TestRecoveryPointCleanup_KeepDaysZeroKeepsEverything(t *testing.T) {
	cl := rpcClient(t)
	job := rpcCleanupJob(t, cl, rpcRestore("ancient", "uid-ancient"), time.Now().Add(-400*24*time.Hour))
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 0}

	res := rpcReconcile(t, r, job.Name)

	if !rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("recovery point forgotten with keepDays 0")
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("requeue after %s, want none with keepDays 0", res.RequeueAfter)
	}
}

// Proves: an expired recovery point is not forgotten while its own Restore is
// still running (forget --prune locks the repository), and is once it finished.
func TestRecoveryPointCleanup_WaitsWhileItsRestoreRuns(t *testing.T) {
	rs := rpcRestore("busy", "uid-busy")
	rs.Status.Phase = gameplanev1alpha1.RestorePhaseRunning
	cl := rpcClient(t, rs)
	job := rpcCleanupJob(t, cl, rs, time.Now().Add(-8*24*time.Hour))
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	res := rpcReconcile(t, r, job.Name)
	if !rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("recovery point forgotten while its Restore still runs")
	}
	if res.RequeueAfter != recoveryPointCleanupBusyPoll {
		t.Fatalf("requeue after %s, want %s", res.RequeueAfter, recoveryPointCleanupBusyPoll)
	}

	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: rs.Name}, rs); err != nil {
		t.Fatal(err)
	}
	rs.Status.Phase = gameplanev1alpha1.RestorePhaseFailed
	if err := cl.Status().Update(context.Background(), rs); err != nil {
		t.Fatal(err)
	}
	rpcReconcile(t, r, job.Name)
	if rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("recovery point kept after its Restore finished")
	}
}

// Proves: a Restore recreated under the same name (another UID) does not hold
// back the cleanup of the old Restore's recovery point.
func TestRecoveryPointCleanup_RecreatedRestoreDoesNotBlock(t *testing.T) {
	successor := rpcRestore("reused", "uid-new")
	successor.Status.Phase = gameplanev1alpha1.RestorePhaseRunning
	cl := rpcClient(t, successor)
	job := rpcCleanupJob(t, cl, rpcRestore("reused", "uid-old"), time.Now().Add(-8*24*time.Hour))
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	rpcReconcile(t, r, job.Name)

	if rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("a new Restore with the same name held back an old recovery point")
	}
}

// rpcFailJob marks a cleanup Job as failed for good, as the Job controller does
// once its backoff limit is reached.
func rpcFailJob(t *testing.T, cl client.Client, name string) *batchv1.Job {
	t.Helper()
	job := rpcGetJob(t, cl, name)
	job.Status.Failed = 4
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}}
	if err := cl.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	return job
}

func rpcGone(t *testing.T, cl client.Client, name string) bool {
	t.Helper()
	err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: name}, &batchv1.Job{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return apierrors.IsNotFound(err)
}

// Proves: a cleanup Job that succeeded is removed; a failed one (for example a
// repository locked by a long backup) is replaced by a suspended retry of the
// same forget, without the Job API's selector labels, that waits about an hour
// before it runs.
func TestRecoveryPointCleanup_RemovesSucceededJobRetriesFailedJob(t *testing.T) {
	cl := rpcClient(t)
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}
	done := rpcCleanupJob(t, cl, rpcRestore("done", "uid-done"), time.Now().Add(-8*24*time.Hour))
	failed := rpcCleanupJob(t, cl, rpcRestore("failed", "uid-failed"), time.Now().Add(-8*24*time.Hour))
	for _, job := range []*batchv1.Job{done, failed} {
		rpcReconcile(t, r, job.Name)
	}

	done = rpcGetJob(t, cl, done.Name)
	done.Status.Succeeded = 1
	if err := cl.Status().Update(context.Background(), done); err != nil {
		t.Fatal(err)
	}
	// The API server adds these selector labels to every Job's Pod template.
	failed = rpcGetJob(t, cl, failed.Name)
	failed.Spec.Template.Labels["batch.kubernetes.io/controller-uid"] = "old-uid"
	failed.Spec.Template.Labels["controller-uid"] = "old-uid"
	if err := cl.Update(context.Background(), failed); err != nil {
		t.Fatal(err)
	}
	failed = rpcFailJob(t, cl, failed.Name)
	rpcReconcile(t, r, done.Name)
	rpcReconcile(t, r, failed.Name)

	if !rpcGone(t, cl, done.Name) {
		t.Fatal("succeeded cleanup Job not removed")
	}
	if !rpcGone(t, cl, failed.Name) {
		t.Fatal("failed cleanup Job not replaced")
	}
	retry := rpcGetJob(t, cl, recoveryPointCleanupJobNameFor("uid-failed", 2))
	if !rpcSuspended(retry) {
		t.Fatal("retry of a failed cleanup must be created suspended")
	}
	if retry.Labels[recoveryPointCleanupLabel] != "true" ||
		retry.Annotations[recoveryPointCleanupAttemptAnnotation] != "2" ||
		retry.Annotations[recoveryPointRestoreUIDAnnotation] != "uid-failed" ||
		retry.Annotations[recoveryPointTakenAtAnnotation] != failed.Annotations[recoveryPointTakenAtAnnotation] {
		t.Fatalf("retry does not carry the record: labels=%v annotations=%v", retry.Labels, retry.Annotations)
	}
	for _, key := range []string{"batch.kubernetes.io/controller-uid", "controller-uid"} {
		if _, ok := retry.Spec.Template.Labels[key]; ok {
			t.Fatalf("retry Pod template keeps the old Job's selector label %s", key)
		}
	}
	if retry.Spec.Template.Labels[backupRestoreJobLabel] != backupRestoreJobValue {
		t.Fatal("retry Pod lacks the label the backup egress policy selects")
	}
	id, ok := rpEnv(retry.Spec.Template.Spec.Containers[0], forgetSnapshotIDEnv)
	if !ok || id.Value != rpcSnapshotID {
		t.Fatalf("retry forgets %q, want %q", id.Value, rpcSnapshotID)
	}

	res := rpcReconcile(t, r, retry.Name)
	if !rpcSuspended(rpcGetJob(t, cl, retry.Name)) {
		t.Fatal("retry started before its retry-after time")
	}
	if res.RequeueAfter < 50*time.Minute || res.RequeueAfter > time.Hour+time.Minute {
		t.Fatalf("retry requeued after %s, want about one hour", res.RequeueAfter)
	}
}

// Proves: a retry whose retry-after time has passed runs like any expired
// recovery point.
func TestRecoveryPointCleanup_RetryRunsAfterItsDelay(t *testing.T) {
	cl := rpcClient(t)
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}
	job := rpcCleanupJob(t, cl, rpcRestore("again", "uid-again"), time.Now().Add(-8*24*time.Hour))
	job.Annotations[recoveryPointCleanupAttemptAnnotation] = "2"
	job.Annotations[recoveryPointCleanupRetryAfterAnnotation] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if err := cl.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}

	rpcReconcile(t, r, job.Name)

	if rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("retry not started after its retry-after time")
	}
}

// Proves: after the last attempt the failed Job is kept (the snapshot stays in
// the repository) and no further retry is created.
func TestRecoveryPointCleanup_GivesUpAfterMaxAttempts(t *testing.T) {
	cl := rpcClient(t)
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}
	job := rpcCleanupJob(t, cl, rpcRestore("tired", "uid-tired"), time.Now().Add(-8*24*time.Hour))
	job.Annotations[recoveryPointCleanupAttemptAnnotation] = strconv.Itoa(recoveryPointCleanupMaxAttempts)
	job.Spec.Suspend = ptrTo(false)
	if err := cl.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	rpcFailJob(t, cl, job.Name)

	rpcReconcile(t, r, job.Name)

	rpcGetJob(t, cl, job.Name)
	if !rpcGone(t, cl, recoveryPointCleanupJobNameFor("uid-tired", recoveryPointCleanupMaxAttempts+1)) {
		t.Fatal("a retry was created after the last attempt")
	}
}

// Proves: the wait before a retry grows from one hour and stops at one day.
func TestRecoveryPointCleanup_RetryDelayGrowsToADay(t *testing.T) {
	want := []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour}
	for i, w := range want {
		if got := recoveryPointCleanupRetryDelay(i + 1); got != w {
			t.Fatalf("delay after failed attempt %d = %s, want %s", i+1, got, w)
		}
	}
}

// Proves: a Job that only shares the cleanup Job's name (for example the
// recovery-point Job of a Restore named forget-<uid>) is never taken for the
// record, while an existing real record is accepted on a retry.
func TestRecoveryPointCleanup_ForeignJobWithCleanupNameIsRejected(t *testing.T) {
	victim := rpcRestore("victim", "uid-victim")
	foreign := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: recoveryPointCleanupJobName(victim), Namespace: "ns"}}
	cl := rpcClient(t, foreign)
	creator := &RestoreReconciler{Client: cl}

	if err := creator.ensureRecoveryPointCleanupJob(context.Background(), victim, rpcSnapshotID, "repo", nil, time.Now()); err == nil {
		t.Fatal("a foreign Job with the cleanup Job's name was accepted as the record")
	}

	own := rpcRestore("own", "uid-own")
	rpcCleanupJob(t, cl, own, time.Now())
	if err := creator.ensureRecoveryPointCleanupJob(context.Background(), own, rpcSnapshotID, "repo", nil, time.Now()); err != nil {
		t.Fatalf("existing record of the same Restore rejected: %v", err)
	}
}

// Proves: a missing or unreadable taken-at time keeps the recovery point:
// data is never removed on a guess.
func TestRecoveryPointCleanup_UnreadableTakenAtKeepsPoint(t *testing.T) {
	cl := rpcClient(t)
	job := rpcCleanupJob(t, cl, rpcRestore("odd", "uid-odd"), time.Now().Add(-30*24*time.Hour))
	job.Annotations[recoveryPointTakenAtAnnotation] = "last tuesday"
	if err := cl.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	rpcReconcile(t, r, job.Name)

	if !rpcSuspended(rpcGetJob(t, cl, job.Name)) {
		t.Fatal("recovery point with an unreadable taken-at time was forgotten")
	}
}

// Proves: only Jobs carrying the cleanup label are touched.
func TestRecoveryPointCleanup_IgnoresOtherJobs(t *testing.T) {
	other := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "someone-elses", Namespace: "ns", Annotations: map[string]string{
			recoveryPointTakenAtAnnotation: time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339),
		}},
		Spec: batchv1.JobSpec{Suspend: ptrTo(true)},
	}
	cl := rpcClient(t, other)
	r := &RecoveryPointCleanupReconciler{Client: cl, KeepDays: 7}

	rpcReconcile(t, r, other.Name)

	if !rpcSuspended(rpcGetJob(t, cl, other.Name)) {
		t.Fatal("a Job without the cleanup label was started")
	}
}
