package controller

import (
	"errors"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func pointRepository(name string, uid types.UID) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: uid, Labels: map[string]string{backupDestinationLabel: "true"}},
		Data:       map[string][]byte{"repo": []byte("s3:example/" + name), "password": []byte("fixture")},
	}
}

// Start before pinning. Source and target belong to different servers and
// use different credentials. The source repository is also first alphabetically.
func panelResticFixture(t *testing.T, target *corev1.Secret) *RestoreReconciler {
	t.Helper()
	source := &gp.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "original", Namespace: "ns", UID: "source-uid"}}
	extras := []client.Object{source, pointRepository("repo", "source-repo")}
	if target != nil {
		extras = append(extras, target)
	}
	r, _, _ := restoreLifecycleFixture(t, extras...)
	r.PreRestoreRecoveryPoint = true
	var backup gp.Backup
	if err := r.Get(t.Context(), client.ObjectKey{Name: "backup", Namespace: "ns"}, &backup); err != nil {
		t.Fatal(err)
	}
	backup.UID = "backup-uid"
	backup.Spec.ServerRef.Name = source.Name
	backup.Annotations = map[string]string{accessDestinationUID: "source-repo", accessServerUID: string(source.UID)}
	if err := r.Update(t.Context(), &backup); err != nil {
		t.Fatal(err)
	}
	rs := rpGetRestore(t, r)
	rs.Annotations = map[string]string{
		accessBackupUID: string(backup.UID), accessSourceServerUID: string(source.UID), accessServerUID: "server-uid",
		pointDestinationName: "target", pointDestinationUID: "target-repo",
	}
	if err := r.Update(t.Context(), rs); err != nil {
		t.Fatal(err)
	}
	rs.Status = gp.RestoreStatus{}
	if err := r.Status().Update(t.Context(), rs); err != nil {
		t.Fatal(err)
	}
	return r
}

func checkPointRepository(t *testing.T, job *batchv1.Job, want string) {
	t.Helper()
	found := map[string]bool{}
	for _, c := range job.Spec.Template.Spec.Containers {
		for _, key := range []string{"RESTIC_REPOSITORY", "RESTIC_PASSWORD"} {
			e, ok := rpEnv(c, key)
			if !ok {
				continue
			}
			if e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil || e.ValueFrom.SecretKeyRef.Name != want {
				t.Fatalf("%s worker %s references an unexpected %s, want Secret %q", job.Name, c.Name, key, want)
			}
			found[key] = true
		}
	}
	if len(found) != 2 {
		t.Fatalf("%s missing repository credentials: %v", job.Name, found)
	}
}

func TestPanelResticRestoreKeepsTargetFilesInTargetRepository(t *testing.T) {
	r := panelResticFixture(t, pointRepository("target", "target-repo"))
	lifecyclePasses(t, r, rpRestoreName, 1)
	rs := rpGetRestore(t, r)
	if rs.Status.Source == nil || rs.Status.Source.BackupUID != "backup-uid" || rs.Annotations[sourceDestinationUID] != "source-repo" {
		t.Fatalf("source was not pinned: %+v %v", rs.Status.Source, rs.Annotations)
	}
	point := rpWaitForRecoveryJob(t, r)
	if point.Annotations[accessDestinationUID] != "target-repo" {
		t.Fatal("worker lost the approved target UID")
	}
	checkPointRepository(t, point, "target")
	rpFinishRecoveryJob(t, r, point, rpSnapshotID)
	rpPassesUntil(t, r, func() bool { _, ok := rpGetJob(t, r, rpRestoreJob); return ok })
	cleanup, ok := rpGetJob(t, r, rpCleanupJob)
	if !ok || !rpcSuspended(cleanup) || cleanup.Annotations[accessDestinationUID] != "target-repo" {
		t.Fatal("missing suspended cleanup for approved target")
	}
	checkPointRepository(t, cleanup, "target")
	restore, _ := rpGetJob(t, r, rpRestoreJob)
	checkPointRepository(t, restore, "repo")
	if p := rpGetRestore(t, r).Status.PreRestoreSnapshot; p == nil || p.RepoSecretName != "target" || p.SnapshotID != rpSnapshotID {
		t.Fatalf("incorrect recovery instructions: %+v", p)
	}
}

func requireRestoreRefusal(t *testing.T, r *RestoreReconciler) {
	t.Helper()
	rpPassesUntil(t, r, func() bool { return rpGetRestore(t, r).Status.Phase == gp.RestorePhaseFailed })
	if len(lifecycleJobs(t, r)) != 0 || lifecycleServer(t, r).Annotations[restoreGuardAnnotation] != "" {
		t.Fatal("rejected destination left a worker or a target lock")
	}
}

func TestPanelRecoveryPointNeverFallsBackToSource(t *testing.T) {
	unlabelled := pointRepository("target", "target-repo")
	unlabelled.Labels = nil
	incomplete := pointRepository("target", "target-repo")
	delete(incomplete.Data, "password")
	for name, secret := range map[string]*corev1.Secret{
		"absent": nil, "replaced": pointRepository("target", "replacement"), "unlabelled": unlabelled, "incomplete": incomplete,
	} {
		t.Run(name, func(t *testing.T) { requireRestoreRefusal(t, panelResticFixture(t, secret)) })
	}
	for _, tc := range []string{"name", "uid", "policy", "policy-uid"} {
		t.Run(tc, func(t *testing.T) {
			r := panelResticFixture(t, pointRepository("target", "target-repo"))
			switch tc {
			case "name", "uid":
				rs := rpGetRestore(t, r)
				if tc == "name" {
					delete(rs.Annotations, pointDestinationName)
				} else {
					rs.Annotations[pointDestinationUID] = ""
				}
				if err := r.Update(t.Context(), rs); err != nil {
					t.Fatal(err)
				}
			case "policy", "policy-uid":
				target := lifecycleServer(t, r)
				target.Spec.BackupPolicy = &gp.InlineBackupPolicy{RepoRef: gp.SecretKeySelector{Name: "target"}}
				if tc == "policy" {
					target.Spec.BackupPolicy.RepoRef.Name = "repo"
				} else {
					target.Annotations = map[string]string{accessDestinationUID: "old-target"}
				}
				if err := r.Update(t.Context(), target); err != nil {
					t.Fatal(err)
				}
			}
			requireRestoreRefusal(t, r)
		})
	}
}

func TestPinnedRestoreChecksRepositoryAtWorkerCreation(t *testing.T) {
	for _, phase := range []gp.RestorePhase{gp.RestorePhaseSuspending, gp.RestorePhaseRunning} {
		t.Run(string(phase), func(t *testing.T) {
			r := panelResticFixture(t, nil)
			r.PreRestoreRecoveryPoint = false
			rpPassesUntil(t, r, func() bool { return rpGetRestore(t, r).Status.Phase == phase })
			if err := r.Delete(t.Context(), pointRepository("repo", "source-repo")); err != nil {
				t.Fatal(err)
			}
			if err := r.Create(t.Context(), pointRepository("repo", "other-uid")); err != nil {
				t.Fatal(err)
			}
			requireRestoreRefusal(t, r)
		})
	}
}

func TestUploadRecoveryPointRefusesStalePolicyPin(t *testing.T) {
	r, gs, _ := restoreLifecycleFixture(t, pointRepository("own", "new-uid"), pointRepository("fallback", "another-uid"))
	gs.Annotations = map[string]string{accessDestinationUID: "old-uid"}
	gs.Spec.BackupPolicy = &gp.InlineBackupPolicy{RepoRef: gp.SecretKeySelector{Name: "own"}}
	if _, err := r.uploadRecoveryPointSource(t.Context(), "ns", gs, nil); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("stale destination did not stop upload restore: %v", err)
	}
	gs.Annotations[accessDestinationUID] = "new-uid"
	want, err := r.uploadRecoveryPointSource(t.Context(), "ns", gs, nil)
	if err != nil || want.RepoSecretName != "own" || want.Approval[accessDestinationUID] != "new-uid" {
		t.Fatalf("approved upload destination not preserved: %+v, %v", want, err)
	}
}

func TestCleanupChecksReviewedRepositoryBeforeStartAndRetry(t *testing.T) {
	cl := rpcClient(t, pointRepository("target", "original"))
	rs := rpcRestore("deleted", "uid-deleted")
	approval := map[string]string{accessDestinationUID: "original"}
	creator := RestoreReconciler{Client: cl}
	if err := creator.ensureRecoveryPointCleanupJob(t.Context(), rs, rpcSnapshotID, "target", approval, time.Now().Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	name := recoveryPointCleanupJobName(rs)
	job := rpcGetJob(t, cl, name)
	// The cached Secret can still show the approved object long after replacement.
	live := rpcClient(t, job.DeepCopy(), pointRepository("target", "replacement"))
	r := &RecoveryPointCleanupReconciler{Client: cl, APIReader: live, KeepDays: 7}
	if result := rpcReconcile(t, r, name); result.RequeueAfter <= 0 || !rpcSuspended(rpcGetJob(t, cl, name)) {
		t.Fatal("cleanup used a replacement repository")
	}
	r.APIReader = cl
	rpcReconcile(t, r, name)
	if rpcSuspended(rpcGetJob(t, cl, name)) {
		t.Fatal("approved cleanup did not start")
	}
	rpcFailJob(t, cl, name)
	rpcReconcile(t, r, name)
	retry := rpcGetJob(t, cl, recoveryPointCleanupJobNameFor(string(rs.UID), 2))
	if !rpcSuspended(retry) || !matchingPointApproval(retry, "target", approval) {
		t.Fatal("retry dropped repository approval")
	}
	checkPointRepository(t, retry, "target")
}
