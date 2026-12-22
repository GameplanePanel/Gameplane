package controller

import (
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func ttlJob(name, ownerKind string, owner metav1.Object, finished bool) *batchv1.Job {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: owner.GetNamespace(),
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(owner, gameplanev1alpha1.GroupVersion.WithKind(ownerKind))},
	}}
	if finished {
		job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	}
	return job
}

func ttlOf(t *testing.T, c client.Client, ns, name string) *int32 {
	t.Helper()
	var job batchv1.Job
	if err := c.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &job); err != nil {
		t.Fatal(err)
	}
	return job.Spec.TTLSecondsAfterFinished
}

func TestBackupResultRecorded(t *testing.T) {
	cases := []struct {
		phase    gameplanev1alpha1.BackupPhase
		snapshot string
		want     bool
	}{
		{phase: gameplanev1alpha1.BackupPhaseRunning},
		{phase: gameplanev1alpha1.BackupPhaseSucceeded},
		{phase: gameplanev1alpha1.BackupPhaseSucceeded, snapshot: "deadbeef", want: true},
		{phase: gameplanev1alpha1.BackupPhaseFailed, want: true},
	}
	for _, tc := range cases {
		b := &gameplanev1alpha1.Backup{Status: gameplanev1alpha1.BackupStatus{Phase: tc.phase, SnapshotID: tc.snapshot}}
		if got := backupResultRecorded(b); got != tc.want {
			t.Errorf("%s/%q: recorded = %v, want %v", tc.phase, tc.snapshot, got, tc.want)
		}
	}
}

func TestExpireFinishedJob(t *testing.T) {
	owner := &gameplanev1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns", UID: "b-uid"}}
	other := &gameplanev1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "o", Namespace: "ns", UID: "o-uid"}}
	preset := ttlJob("preset", "Backup", owner, true)
	preset.Spec.TTLSecondsAfterFinished = ptrTo(int32(5))
	c := fake.NewClientBuilder().WithScheme(wipeScheme(t)).WithObjects(
		ttlJob("done", "Backup", owner, true), ttlJob("running", "Backup", owner, false),
		ttlJob("foreign", "Backup", other, true), preset,
	).Build()
	for _, name := range []string{"done", "running", "foreign", "preset", "missing"} {
		if err := expireFinishedJob(t.Context(), c, name, owner); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got := ttlOf(t, c, "ns", "done"); got == nil || *got != finishedJobTTLSeconds {
		t.Errorf("done TTL = %v, want %d", got, finishedJobTTLSeconds)
	}
	for _, name := range []string{"running", "foreign"} {
		if got := ttlOf(t, c, "ns", name); got != nil {
			t.Errorf("%s TTL = %d, want none", name, *got)
		}
	}
	if got := ttlOf(t, c, "ns", "preset"); got == nil || *got != 5 {
		t.Errorf("preset TTL = %v, want 5", got)
	}
}

func TestRestoreReconcileExpiresFinishedJobs(t *testing.T) {
	cases := []struct {
		name         string
		phase        gameplanev1alpha1.RestorePhase
		recorded     bool
		wantRestore  bool
		wantRecovery bool
	}{
		{name: "terminal", phase: gameplanev1alpha1.RestorePhaseSucceeded, recorded: true, wantRestore: true, wantRecovery: true},
		{name: "failed without recovery point", phase: gameplanev1alpha1.RestorePhaseFailed, wantRestore: true, wantRecovery: true},
		{name: "running with recovery point", phase: gameplanev1alpha1.RestorePhaseRunning, recorded: true, wantRecovery: true},
		{name: "running without recovery point", phase: gameplanev1alpha1.RestorePhaseRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs := &gameplanev1alpha1.Restore{
				ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "ns", UID: "rs-uid"},
				Spec: gameplanev1alpha1.RestoreSpec{
					ServerRef: gameplanev1alpha1.LocalObjectRef{Name: "smp"},
					BackupRef: &gameplanev1alpha1.LocalObjectRef{Name: "gone"},
				},
				Status: gameplanev1alpha1.RestoreStatus{Phase: tc.phase},
			}
			if tc.recorded {
				rs.Status.PreRestoreSnapshot = &gameplanev1alpha1.RestorePreRestoreSnapshot{SnapshotID: "deadbeef", RepoSecretName: "repo"}
			}
			recovery := restoreRecoveryPointJobName(rs)
			c := fake.NewClientBuilder().WithScheme(wipeScheme(t)).
				WithStatusSubresource(&gameplanev1alpha1.Restore{}).
				WithObjects(rs, ttlJob("restore-rs", "Restore", rs, true), ttlJob(recovery, "Restore", rs, true)).Build()
			r := &RestoreReconciler{Client: c, Scheme: c.Scheme()}
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rs)}); err != nil {
				t.Fatal(err)
			}
			if got := ttlOf(t, c, "ns", "restore-rs") != nil; got != tc.wantRestore {
				t.Errorf("restore Job has TTL = %v, want %v", got, tc.wantRestore)
			}
			if got := ttlOf(t, c, "ns", recovery) != nil; got != tc.wantRecovery {
				t.Errorf("recovery-point Job has TTL = %v, want %v", got, tc.wantRecovery)
			}
		})
	}
}
