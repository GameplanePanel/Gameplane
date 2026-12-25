package controller

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// finishedJobTTLSeconds is how long a finished backup, restore or
// recovery-point Job is kept once its result is recorded. Its Completed pods
// hold pvc-protection on the data claim, which otherwise keeps a deleted
// server's claim Terminating for good.
const finishedJobTTLSeconds int32 = 600

// jobFinished reports whether the Job controller has ended job.
func jobFinished(job *batchv1.Job) bool {
	for _, c := range job.Status.Conditions {
		if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

// backupResultRecorded reports whether b's status no longer needs its Job: a
// final failure, or a success with the snapshot ID read from the pod logs.
func backupResultRecorded(b *gameplanev1alpha1.Backup) bool {
	return b.Status.Phase == gameplanev1alpha1.BackupPhaseFailed ||
		(b.Status.Phase == gameplanev1alpha1.BackupPhaseSucceeded && b.Status.SnapshotID != "")
}

// expireFinishedJob sets the TTL on the finished Job name that owner controls,
// unless it already has one. Call it only once the result is persisted.
func expireFinishedJob(ctx context.Context, c client.Client, name string, owner metav1.Object) error {
	var job batchv1.Job
	if err := c.Get(ctx, types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}, &job); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return nil
		}
		return fmt.Errorf("get finished job %s/%s: %w", owner.GetNamespace(), name, err)
	}
	if !metav1.IsControlledBy(&job, owner) || !jobFinished(&job) || job.Spec.TTLSecondsAfterFinished != nil {
		return nil
	}
	base := job.DeepCopy()
	job.Spec.TTLSecondsAfterFinished = ptrTo(finishedJobTTLSeconds)
	if err := c.Patch(ctx, &job, client.MergeFrom(base)); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("set TTL on finished job %s/%s: %w", job.Namespace, job.Name, err)
	}
	return nil
}
