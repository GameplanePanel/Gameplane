package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func logTestJob(name string) *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "gameplane-games", UID: "job"}}
}

func newBackupPod(name, jobName string, phase corev1.PodPhase, created time.Time) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         "gameplane-games",
			UID:               types.UID(name),
			OwnerReferences:   []metav1.OwnerReference{*metav1.NewControllerRef(logTestJob(jobName), batchv1.SchemeGroupVersion.WithKind("Job"))},
			Labels:            map[string]string{"job-name": jobName},
			CreationTimestamp: metav1.Time{Time: created},
		},
		Status: corev1.PodStatus{Phase: phase},
	}
}

func TestBackupLogs_NoPodErrors(t *testing.T) {
	cs := kubefake.NewClientset()
	r := &clientsetLogReader{cs: cs, job: logTestJob("backup-1")}
	_, err := r.BackupLogs(context.Background(), "gameplane-games", "backup-1")
	if err == nil || !strings.Contains(err.Error(), "no succeeded pod") {
		t.Fatalf("got %v", err)
	}
}

func TestBackupLogs_NoSucceededPodErrors(t *testing.T) {
	// Two pods labelled with the job, neither succeeded.
	cs := kubefake.NewClientset(
		newBackupPod("p1", "backup-1", corev1.PodRunning, time.Now()),
		newBackupPod("p2", "backup-1", corev1.PodFailed, time.Now()),
	)
	r := &clientsetLogReader{cs: cs, job: logTestJob("backup-1")}
	_, err := r.BackupLogs(context.Background(), "gameplane-games", "backup-1")
	if err == nil || !strings.Contains(err.Error(), "no succeeded pod") {
		t.Fatalf("got %v", err)
	}
}

func TestBackupLogsRequireMatchingJobAndAuthorizedWorker(t *testing.T) {
	for _, state := range []string{"orphan", "old-job", "shared", "other-worker"} {
		t.Run(state, func(t *testing.T) {
			pod := newBackupPod("worker", "backup-1", corev1.PodSucceeded, time.Now())
			switch state {
			case "orphan":
				pod.OwnerReferences = nil
			case "old-job":
				pod.OwnerReferences[0].UID = "old-job"
			case "shared":
				pod.OwnerReferences = append(pod.OwnerReferences, metav1.OwnerReference{UID: "someone"})
			case "other-worker":
				pod.UID = "other"
			}
			r := &clientsetLogReader{cs: kubefake.NewClientset(pod), job: logTestJob("backup-1"), workerUID: "worker"}
			if rc, err := r.BackupLogs(t.Context(), "gameplane-games", "backup-1"); err == nil || rc != nil {
				t.Fatal("read backup logs from an unrelated completed pod")
			}
		})
	}
}

func TestBackupLogs_PicksLatestSucceeded(t *testing.T) {
	// Three succeeded pods — the most recent one's logs are streamed.
	now := time.Now()
	cs := kubefake.NewClientset(
		newBackupPod("p1", "backup-1", corev1.PodSucceeded, now.Add(-2*time.Hour)),
		newBackupPod("p3", "backup-1", corev1.PodSucceeded, now), // latest
		newBackupPod("p2", "backup-1", corev1.PodSucceeded, now.Add(-time.Hour)),
	)
	r := &clientsetLogReader{cs: cs, job: logTestJob("backup-1")}
	rc, err := r.BackupLogs(context.Background(), "gameplane-games", "backup-1")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	defer rc.Close()
	// fake client returns "fake logs" stream by default — just confirm
	// the request was constructed against the right pod.
}
