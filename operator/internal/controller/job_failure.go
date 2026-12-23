package controller

import (
	"context"
	"fmt"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// maxJobFailureDetails bounds the summary, headline included, so a Job with
// many failed Pods cannot grow a status message without limit.
const maxJobFailureDetails = 5

// jobFailureSummary describes why job failed: headline, the Job's failure
// reason, then the exit code and reason of each failed container. It outlives
// the Job and its logs once stored in a status. Only Pods of this exact Job
// count. Raw termination messages can contain repository credentials, so they
// are never copied.
func jobFailureSummary(ctx context.Context, reader client.Reader, job *batchv1.Job, headline string) string {
	details := []string{headline}
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue && condition.Reason != "" {
			details = append(details, condition.Reason)
		}
	}
	if job.UID == "" {
		return strings.Join(details, "; ")
	}
	var pods corev1.PodList
	if err := reader.List(ctx, &pods, client.InNamespace(job.Namespace)); err != nil {
		details = append(details, "worker diagnostics unavailable")
		return strings.Join(details, "; ")
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if !metav1.IsControlledBy(pod, job) {
			continue
		}
		statuses := append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
		for _, status := range statuses {
			terminated := status.State.Terminated
			if terminated == nil || terminated.ExitCode == 0 {
				continue
			}
			details = append(details, fmt.Sprintf("Pod %s container %s exited %d (%s)", pod.Name, status.Name, terminated.ExitCode, terminated.Reason))
			if len(details) >= maxJobFailureDetails {
				return strings.Join(details, "; ")
			}
		}
	}
	return strings.Join(details, "; ")
}
