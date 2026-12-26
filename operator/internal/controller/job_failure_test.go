package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func failedJobPod(name string, job *batchv1.Job, exitCode int32) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: job.Namespace, OwnerReferences: []metav1.OwnerReference{
			*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job")),
		}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "restic",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: exitCode, Reason: "Error", Message: "Fatal: https://user:secret@example.invalid refused",
			}},
		}}},
	}
}

func TestJobFailureSummaryIsBounded(t *testing.T) {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "copy", Namespace: "ns", UID: "copy-uid"},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded",
		}}},
	}
	builder := fake.NewClientBuilder()
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		builder = builder.WithObjects(failedJobPod(name, job, 1))
	}
	got := jobFailureSummary(t.Context(), builder.Build(), job, "copy failed")
	if n := len(strings.Split(got, "; ")); n != maxJobFailureDetails {
		t.Errorf("summary has %d parts, want %d: %s", n, maxJobFailureDetails, got)
	}
}

func TestJobFailureSummaryWithoutPodAccess(t *testing.T) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "copy", Namespace: "ns", UID: "copy-uid"}}
	c := interceptor.NewClient(fake.NewClientBuilder().Build(), interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("refused")
		},
	})
	if got, want := jobFailureSummary(t.Context(), c, job, "copy failed"), "copy failed; worker diagnostics unavailable"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

// The Job and its logs are deleted ten minutes after a failure, so the Backup
// itself must say how the worker ended, without any repository credentials.
func TestBackupKeepsWorkerFailureInStatus(t *testing.T) {
	const want = "backup job reported Failed; BackoffLimitExceeded; Pod worker container restic exited 12 (Error)"
	fail := func(t *testing.T, r *BackupReconciler, name string) *batchv1.Job {
		t.Helper()
		var job batchv1.Job
		if err := r.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: name}, &job); err != nil {
			t.Fatal(err)
		}
		if job.UID == "" { // the fake client assigns none
			job.UID = "copy-uid"
			if err := r.Update(t.Context(), &job); err != nil {
				t.Fatal(err)
			}
		}
		job.Status.Conditions = []batchv1.JobCondition{{
			Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded",
		}}
		if err := r.Status().Update(t.Context(), &job); err != nil {
			t.Fatal(err)
		}
		if err := r.Create(t.Context(), failedJobPod("worker", &job, 12)); err != nil {
			t.Fatal(err)
		}
		return &job
	}

	t.Run("while preparing the worker", func(t *testing.T) {
		r, _ := guardFixtureWorkers(t, false, guardBackup("nightly"))
		budgetPass(t, r, "nightly")
		fail(t, r, "nightly")
		budgetPass(t, r, "nightly")
		if b := guardGetBackup(t, r, "nightly"); b.Status.Phase != gameplanev1alpha1.BackupPhaseFailed || b.Status.Message != want {
			t.Errorf("status = %s %q, want Failed %q", b.Status.Phase, b.Status.Message, want)
		}
	})

	t.Run("while copying", func(t *testing.T) {
		r, _ := guardFixtureWorkers(t, false, guardBackup("nightly"))
		budgetPass(t, r, "nightly")
		job := fail(t, r, "nightly")
		b := guardGetBackup(t, r, "nightly")
		if _, err := r.mirrorJobStatus(t.Context(), b, job); err != nil {
			t.Fatal(err)
		}
		b = guardGetBackup(t, r, "nightly")
		var completed string
		for _, c := range b.Status.Conditions {
			if c.Type == "Completed" {
				completed = c.Message
			}
		}
		if b.Status.Message != want || completed != want {
			t.Errorf("message = %q, Completed message = %q, want %q", b.Status.Message, completed, want)
		}
	})
}
