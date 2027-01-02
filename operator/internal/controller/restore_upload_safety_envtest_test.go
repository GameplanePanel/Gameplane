//go:build envtest

package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// requireUploadFailed waits for the Restore to fail with a message holding
// every part, and checks the server stays stopped.
func requireUploadFailed(t *testing.T, ns, rsName string, parts ...string) *gameplanev1alpha1.Restore {
	t.Helper()
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, rsName)
		if r.Status.Phase != gameplanev1alpha1.RestorePhaseFailed {
			return false, describeRestoreStatus(r)
		}
		for _, p := range parts {
			if !strings.Contains(r.Status.Message, p) {
				return false, "message: " + r.Status.Message
			}
		}
		return true, ""
	})
	if gs := getGameServer(t, ns, "smp"); !gs.Spec.Suspend {
		t.Fatal("server was resumed after a failed copy")
	}
	return getRestore(t, ns, rsName)
}

// failRollbackPod ends a rollback worker Failed, finished three minutes ago so
// the next attempt is due at once.
func failRollbackPod(t *testing.T, ns, name string) {
	t.Helper()
	var pod corev1.Pod
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &pod); err != nil {
		t.Fatalf("get pod %s: %v", name, err)
	}
	pod.Status.Phase = corev1.PodFailed
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "worker",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode:   1,
			Message:    `{"copiedVolumes":[],"error":"target mount: input/output error","safetyCopy":"rollback-failed","rollbackError":"target mount: input/output error","touchedVolumes":["primary"]}`,
			FinishedAt: metav1.NewTime(time.Now().Add(-3 * time.Minute)),
		}},
	}}
	if err := k8sClient.Status().Update(context.Background(), &pod); err != nil {
		t.Fatalf("fail pod %s: %v", name, err)
	}
}

func waitForPod(t *testing.T, ns, name string) {
	t.Helper()
	eventually(t, func() (bool, string) {
		_, err := getPodIfPresent(ns, name)
		return err == nil, "waiting for pod " + name
	})
}

// A copy worker that put every volume back reports it; the restore fails with
// that and the staging claim goes.
func TestRestoreUpload_RolledBackCopyKeepsServerStopped(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-back")
	finishWorkerPod(t, ns, "rs-back-copy", corev1.PodFailed,
		`{"copiedVolumes":[],"error":"volume \"primary\": disk full","safetyCopy":"rolled-back","restoredVolumes":["primary"]}`)

	r := requireUploadFailed(t, ns, "rs-back", `copy failed: volume "primary": disk full`, "the server's data was put back as it was")
	if sc := r.Status.Upload.SafetyCopy; sc == nil || sc.Phase != gameplanev1alpha1.SafetyCopyRolledBack || sc.RollbackAttempts != 0 {
		t.Fatalf("safety copy status = %+v", sc)
	}
	requireNoStagingClaim(t, ns, "rs-back")
}

// A copy worker killed without a report is followed by a rollback worker.
func TestRestoreUpload_KilledCopyIsRolledBack(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-kill")
	finishWorkerPod(t, ns, "rs-kill-copy", corev1.PodFailed, "")

	waitForPod(t, ns, "rs-kill-rollback-1")
	pod, err := getPodIfPresent(ns, "rs-kill-rollback-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(append(pod.Spec.Containers[0].Command, pod.Spec.Containers[0].Args...), " "), "rollback") {
		t.Fatalf("rollback pod runs %v %v", pod.Spec.Containers[0].Command, pod.Spec.Containers[0].Args)
	}
	finishWorkerPod(t, ns, "rs-kill-rollback-1", corev1.PodSucceeded, `{"copiedVolumes":[],"safetyCopy":"rolled-back","restoredVolumes":["primary"]}`)

	r := requireUploadFailed(t, ns, "rs-kill", "the server's data was put back as it was")
	if sc := r.Status.Upload.SafetyCopy; sc == nil || sc.Phase != gameplanev1alpha1.SafetyCopyRolledBack || sc.RollbackAttempts != 1 {
		t.Fatalf("safety copy status = %+v", sc)
	}
	requireNoStagingClaim(t, ns, "rs-kill")
}

// After three failed rollback workers the staging claim is kept, without its
// owner, so neither the failure nor deleting the Restore removes it.
func TestRestoreUpload_FailedRollbacksKeepStagingClaim(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-keep")
	finishWorkerPod(t, ns, "rs-keep-copy", corev1.PodFailed, "")
	for _, name := range []string{"rs-keep-rollback-1", "rs-keep-rollback-2", "rs-keep-rollback-3"} {
		waitForPod(t, ns, name)
		failRollbackPod(t, ns, name)
	}

	r := requireUploadFailed(t, ns, "rs-keep", "failed 3 times", "input/output error", "volumes primary of smp may be partly replaced", "kept on claim rs-keep-staging until an administrator deletes it")
	sc := r.Status.Upload.SafetyCopy
	if sc == nil || sc.Phase != gameplanev1alpha1.SafetyCopyKept || sc.KeptClaimName != "rs-keep-staging" || sc.KeepUntil != nil || sc.RollbackAttempts != 3 {
		t.Fatalf("safety copy status = %+v", sc)
	}
	var pvc corev1.PersistentVolumeClaim
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "rs-keep-staging"}, &pvc); err != nil {
		t.Fatalf("kept claim: %v", err)
	}
	if !pvc.DeletionTimestamp.IsZero() || len(pvc.OwnerReferences) != 0 || pvc.Labels[safetyCopyKeptLabel] != "true" ||
		pvc.Annotations[recoveryPointRestoreNameAnnotation] != "rs-keep" || pvc.Annotations[recoveryPointRestoreUIDAnnotation] != string(r.UID) {
		t.Fatalf("kept claim = %+v", pvc.ObjectMeta)
	}
}

// A copy Pod deleted while it ran is followed by a rollback worker.
func TestRestoreUpload_DeletedCopyPodIsRolledBack(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-del")
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-del")
		return safetyCopyPhase(r) == gameplanev1alpha1.SafetyCopyTaking, describeRestoreStatus(r)
	})
	pod, err := getPodIfPresent(ns, "rs-del-copy")
	if err != nil {
		t.Fatal(err)
	}
	if err := k8sClient.Delete(context.Background(), pod); err != nil {
		t.Fatalf("delete copy pod: %v", err)
	}
	waitForPod(t, ns, "rs-del-rollback-1")
	finishWorkerPod(t, ns, "rs-del-rollback-1", corev1.PodSucceeded, `{"copiedVolumes":[],"safetyCopy":"rolled-back","restoredVolumes":["primary"]}`)
	requireUploadFailed(t, ns, "rs-del", "the server's data was put back as it was")
	requireNoStagingClaim(t, ns, "rs-del")
}

// markServerStatefulSetObserved fakes the StatefulSet controller (envtest has
// none): the restore stamps the stopped Pod template before its copy, which
// bumps the generation, and a failed restore's cleanup waits until the
// StatefulSet has observed it.
func markServerStatefulSetObserved(t *testing.T, ns, name string) {
	t.Helper()
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ss appsv1.StatefulSet
		if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &ss); err != nil {
			return err
		}
		ss.Status.ObservedGeneration = ss.Generation
		return k8sClient.Status().Update(context.Background(), &ss)
	})
	if err != nil {
		t.Fatalf("mark statefulset observed: %v", err)
	}
}

// Deleting a Restore while its copy runs keeps the Restore and its copy Pod
// until the copy ends (spec 048, T031): a failed copy is put back first, then
// the Restore and its staging claim go.
func TestRestoreUpload_DeletedRestoreFinishesTheCopy(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-gone")
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-gone")
		return safetyCopyPhase(r) == gameplanev1alpha1.SafetyCopyTaking, describeRestoreStatus(r)
	})
	if err := k8sClient.Delete(context.Background(), getRestore(t, ns, "rs-gone")); err != nil {
		t.Fatalf("delete restore: %v", err)
	}
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-gone")
		return !r.DeletionTimestamp.IsZero(), "waiting for the deletion to be recorded"
	})
	// Two poll intervals: the reconciler sees the deletion at least once.
	time.Sleep(2 * uploadPollInterval)
	if _, err := getPodIfPresent(ns, "rs-gone-copy"); err != nil {
		t.Fatalf("copy pod went while it ran: %v", err)
	}
	if r := getRestore(t, ns, "rs-gone"); safetyCopyPhase(r) != gameplanev1alpha1.SafetyCopyTaking {
		t.Fatalf("restore left the copy: %s", describeRestoreStatus(r))
	}
	markServerStatefulSetObserved(t, ns, "smp")
	finishWorkerPod(t, ns, "rs-gone-copy", corev1.PodFailed,
		`{"copiedVolumes":[],"error":"volume \"primary\": disk full","safetyCopy":"rolled-back","restoredVolumes":["primary"]}`)
	eventually(t, func() (bool, string) {
		var r gameplanev1alpha1.Restore
		err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "rs-gone"}, &r)
		if apierrors.IsNotFound(err) {
			return true, ""
		}
		return false, fmt.Sprintf("restore still there: %v %s", err, describeRestoreStatus(&r))
	})
	requireNoStagingClaim(t, ns, "rs-gone")
}

// A copy that stops without a report after its Restore was deleted is still
// put back: the rollback worker starts for the deleted Restore, and the
// Restore goes once the old data is back.
func TestRestoreUpload_DeletedRestoreRollsBackAKilledCopy(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-gone2")
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-gone2")
		return safetyCopyPhase(r) == gameplanev1alpha1.SafetyCopyTaking, describeRestoreStatus(r)
	})
	if err := k8sClient.Delete(context.Background(), getRestore(t, ns, "rs-gone2")); err != nil {
		t.Fatalf("delete restore: %v", err)
	}
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-gone2")
		return !r.DeletionTimestamp.IsZero(), "waiting for the deletion to be recorded"
	})
	markServerStatefulSetObserved(t, ns, "smp")
	finishWorkerPod(t, ns, "rs-gone2-copy", corev1.PodFailed, "")
	waitForPod(t, ns, "rs-gone2-rollback-1")
	finishWorkerPod(t, ns, "rs-gone2-rollback-1", corev1.PodSucceeded, `{"copiedVolumes":[],"safetyCopy":"rolled-back","restoredVolumes":["primary"]}`)
	eventually(t, func() (bool, string) {
		var r gameplanev1alpha1.Restore
		err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "rs-gone2"}, &r)
		if apierrors.IsNotFound(err) {
			return true, ""
		}
		return false, fmt.Sprintf("restore still there: %v %s", err, describeRestoreStatus(&r))
	})
	requireNoStagingClaim(t, ns, "rs-gone2")
}

// A rollback worker that disappears counts as failed, and the next one waits
// the retry delay instead of starting at once (spec 048 FR-006).
func TestRestoreUpload_VanishedRollbackWorkerWaitsTheRetryDelay(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-vanish")
	finishWorkerPod(t, ns, "rs-vanish-copy", corev1.PodFailed, "")
	waitForPod(t, ns, "rs-vanish-rollback-1")
	pod, err := getPodIfPresent(ns, "rs-vanish-rollback-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := k8sClient.Delete(context.Background(), pod); err != nil {
		t.Fatalf("delete rollback pod: %v", err)
	}
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-vanish")
		_, ok := rollbackFailedAt(r, 1)
		return ok && r.Status.Upload.SafetyCopy.LastRollbackError == "the rollback worker disappeared", describeRestoreStatus(r)
	})
	// Two poll intervals: the reconciler sees the missing worker at least once.
	time.Sleep(2 * uploadPollInterval)
	if _, err := getPodIfPresent(ns, "rs-vanish-rollback-2"); !apierrors.IsNotFound(err) {
		t.Fatalf("the next rollback worker started before the retry delay: %v", err)
	}
	if r := getRestore(t, ns, "rs-vanish"); r.Status.Phase == gameplanev1alpha1.RestorePhaseFailed || safetyCopyPhase(r) != gameplanev1alpha1.SafetyCopyRollingBack {
		t.Fatalf("restore left the roll-back: %s", describeRestoreStatus(r))
	}
}

// A rollback worker that finds no journal reports that nothing was touched:
// the Restore fails saying no volume changed, not that data was put back, and
// the server is started again (FR-002).
func TestRestoreUpload_RollbackWithNothingToUndo(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withRestoreUploadReconciler(t, ns, "standard"))
	bootstrapUploadFixtures(t, ns)
	uploadUntilCopyPod(t, ns, "rs-none")
	finishWorkerPod(t, ns, "rs-none-copy", corev1.PodFailed, "")
	waitForPod(t, ns, "rs-none-rollback-1")
	finishWorkerPod(t, ns, "rs-none-rollback-1", corev1.PodSucceeded, `{"copiedVolumes":[],"safetyCopy":"removed"}`)
	eventually(t, func() (bool, string) {
		r := getRestore(t, ns, "rs-none")
		return r.Status.Phase == gameplanev1alpha1.RestorePhaseFailed, describeRestoreStatus(r)
	})
	r := getRestore(t, ns, "rs-none")
	if !strings.Contains(r.Status.Message, "copy failed before any volume of smp changed") || !strings.Contains(r.Status.Message, "the server is started again") {
		t.Fatalf("message = %q", r.Status.Message)
	}
	markServerStatefulSetObserved(t, ns, "smp")
	eventually(t, func() (bool, string) {
		gs := getGameServer(t, ns, "smp")
		return !gs.Spec.Suspend, "server still stopped"
	})
	if strings.Contains(r.Status.Message, "put back") {
		t.Fatalf("message claims data was put back: %s", r.Status.Message)
	}
	if sc := r.Status.Upload.SafetyCopy; sc == nil || sc.Phase != gameplanev1alpha1.SafetyCopyRemoved {
		t.Fatalf("safety copy status = %+v", sc)
	}
	requireNoStagingClaim(t, ns, "rs-none")
}
