package controller

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// rpDeleteBackup removes the fixture's source Backup, as the forget finalizer
// does once its 45-minute cap expires.
func rpDeleteBackup(t *testing.T, r *RestoreReconciler) {
	t.Helper()
	backup := &gameplanev1alpha1.Backup{}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "backup"}, backup); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(context.Background(), backup); err != nil {
		t.Fatal(err)
	}
}

// Proves: pinning the snapshot also copies the repository reference and capture
// facts from the source Backup into Restore.status.source.
func TestRestoreSource_CopiedWhenSnapshotIsPinned(t *testing.T) {
	r, _, rs := restoreLifecycleFixture(t)
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: rs.Name}, rs); err != nil {
		t.Fatal(err)
	}
	rs.Status.Phase, rs.Status.SnapshotID = "", ""
	if err := r.Status().Update(context.Background(), rs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: rs.Name}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: rs.Name}, rs); err != nil {
		t.Fatal(err)
	}
	if rs.Status.SnapshotID != "snapshot" {
		t.Fatalf("snapshot not pinned: %q", rs.Status.SnapshotID)
	}
	if rs.Status.Source == nil || rs.Status.Source.RepoSecretName != "repo" {
		t.Fatalf("source not copied into status: %+v", rs.Status.Source)
	}
}

// Proves: a Running restic restore with a pinned snapshot survives deletion of
// its source Backup and still runs to completion without the Backup object.
func TestRestoreSource_RunningRestoreSurvivesBackupDeletion(t *testing.T) {
	r, _, rs := restoreLifecycleFixture(t)
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: rs.Name}, rs); err != nil {
		t.Fatal(err)
	}
	rs.Status.Source = &gameplanev1alpha1.RestoreSource{RepoSecretName: "repo"}
	if err := r.Status().Update(context.Background(), rs); err != nil {
		t.Fatal(err)
	}
	lifecyclePasses(t, r, rs.Name, 8)
	if _, ok := rpGetJob(t, r, rpRestoreJob); !ok {
		t.Fatal("restore Job not created")
	}

	rpDeleteBackup(t, r)
	lifecyclePasses(t, r, rs.Name, 5)

	got := rpGetRestore(t, r)
	if got.Status.Phase != gameplanev1alpha1.RestorePhaseRunning || strings.Contains(got.Status.Message, "disappeared") {
		t.Fatalf("running restore was cancelled by deleting its Backup: phase=%s message=%q", got.Status.Phase, got.Status.Message)
	}
	job, ok := rpGetJob(t, r, rpRestoreJob)
	if !ok {
		t.Fatal("restore Job removed after the Backup was deleted")
	}
	now := metav1.Now()
	job.Status.Succeeded, job.Status.StartTime, job.Status.CompletionTime = 1, &now, &now
	if err := r.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	lifecyclePasses(t, r, rs.Name, 5)
	if got := rpGetRestore(t, r); got.Status.Phase != gameplanev1alpha1.RestorePhaseSucceeded {
		t.Fatalf("restore did not complete without its Backup: phase=%s message=%q", got.Status.Phase, got.Status.Message)
	}
}

// Proves: once status.source is set the restore reads only that copy, so a
// Backup changed or recreated under the same name cannot point the restore Job
// at another repository.
func TestRestoreSource_PinnedCopyWinsOverReplacedBackup(t *testing.T) {
	r, _, rs := restoreLifecycleFixture(t)
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: rs.Name}, rs); err != nil {
		t.Fatal(err)
	}
	rs.Status.Source = &gameplanev1alpha1.RestoreSource{RepoSecretName: "repo"}
	if err := r.Status().Update(context.Background(), rs); err != nil {
		t.Fatal(err)
	}
	backup := &gameplanev1alpha1.Backup{}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "backup"}, backup); err != nil {
		t.Fatal(err)
	}
	backup.Spec.RepoRef = &gameplanev1alpha1.SecretKeySelector{Name: "other", Key: "repo"}
	if err := r.Update(context.Background(), backup); err != nil {
		t.Fatal(err)
	}

	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpRestoreJob); return ok })
	job, _ := rpGetJob(t, r, rpRestoreJob)
	for _, env := range job.Spec.Template.Spec.Containers[0].Env {
		if env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil && env.ValueFrom.SecretKeyRef.Name != "repo" {
			t.Fatalf("restore Job reads repository Secret %q, want the pinned %q", env.ValueFrom.SecretKeyRef.Name, "repo")
		}
	}
}

// Proves: a Restore without status.source (already Running at upgrade, or a CSI
// restore) keeps the earlier behaviour and fails when its Backup disappears.
func TestRestoreSource_UnpinnedRestoreStillFailsWhenBackupDisappears(t *testing.T) {
	r, _, rs := restoreLifecycleFixture(t)
	lifecyclePasses(t, r, rs.Name, 8)
	if _, ok := rpGetJob(t, r, rpRestoreJob); !ok {
		t.Fatal("restore Job not created")
	}

	rpDeleteBackup(t, r)
	lifecyclePasses(t, r, rs.Name, 3)

	got := rpGetRestore(t, r)
	if got.Status.Phase != gameplanev1alpha1.RestorePhaseFailed || !strings.Contains(got.Status.Message, "disappeared") {
		t.Fatalf("restore without status.source should fail: phase=%s message=%q", got.Status.Phase, got.Status.Message)
	}
}

// Proves: a CSI source is never copied, so a CSI restore keeps depending on its Backup.
func TestRestoreSource_NotCopiedForVolumeSnapshotSource(t *testing.T) {
	src := &gameplanev1alpha1.Backup{Spec: gameplanev1alpha1.BackupSpec{
		Strategy: "volume-snapshot", RepoRef: &gameplanev1alpha1.SecretKeySelector{Name: "repo"},
	}}
	if got := restoreSourceOf(src); got != nil {
		t.Fatalf("CSI source copied: %+v", got)
	}
}
