package controller

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Two Jobs that run `restic init` against the same empty repository at the
// same time can leave it with two keys and no config file, after which every
// backup fails. So no two backup or recovery-point Jobs for one repository may
// be in their init phase together.
const (
	// repositoryLabel on such a Job and its pods identifies the repository.
	repositoryLabel = "gameplane.local/repository"
	// repositoryInitContainer is the init container that prepares the repository.
	repositoryInitContainer = "restic-init"
	// repositoryBusyReason is the condition reason while waiting.
	repositoryBusyReason  = "RepositoryBusy"
	repositoryBusyMessage = "waiting for another backup to finish preparing the same repository"
	repositoryBusyRequeue = 5 * time.Second
)

// RepositoryGate serialises repository preparation. The Backup and Restore
// reconcilers must share one instance: the operator has a single leader, so
// its mutex plus an uncached List closes the check-then-create gap. A nil gate
// admits every Job.
type RepositoryGate struct {
	mu sync.Mutex
}

// repositoryHash is the repositoryLabel value for a repository address.
func repositoryHash(address string) string {
	normalised := strings.TrimRight(strings.TrimSpace(address), "/")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(normalised)))[:32]
}

// repositoryKey reads the repository Secret and returns the label value of its
// address. It returns "" when the Secret is missing or has no address: the
// Job's pod cannot start then, so it cannot run `restic init`.
func repositoryKey(ctx context.Context, reader client.Reader, namespace, secretName string) (string, error) {
	var s corev1.Secret
	if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: secretName}, &s); err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("read repo Secret %s/%s: %w", namespace, secretName, err)
	}
	address := secretValue(&s, "repo")
	if address == "" {
		return "", nil
	}
	return repositoryHash(address), nil
}

// busy reports, without holding the mutex, whether a Job other than self is
// still preparing the repository of the named Secret. It lets a caller wait
// before it takes anything; admit is the check that counts.
func (g *RepositoryGate) busy(
	ctx context.Context, reader client.Reader, namespace, secretName string, self types.NamespacedName,
) (bool, error) {
	if g == nil {
		return false, nil
	}
	key, err := repositoryKey(ctx, reader, namespace, secretName)
	if err != nil || key == "" {
		return false, err
	}
	return repositoryPreparing(ctx, reader, key, self)
}

// admit labels job with its repository and reports whether it may be created
// now. When admitted the caller creates the Job and then calls release, which
// ends the exclusion. When not admitted release is nil.
func (g *RepositoryGate) admit(
	ctx context.Context, reader client.Reader, job *batchv1.Job, secretName string,
) (release func(), admitted bool, err error) {
	if g == nil {
		return func() {}, true, nil
	}
	key, err := repositoryKey(ctx, reader, job.Namespace, secretName)
	if err != nil {
		return nil, false, err
	}
	if key == "" {
		return func() {}, true, nil
	}
	job.Labels = withLabel(job.Labels, repositoryLabel, key)
	job.Spec.Template.Labels = withLabel(job.Spec.Template.Labels, repositoryLabel, key)
	g.mu.Lock()
	preparing, err := repositoryPreparing(ctx, reader, key, client.ObjectKeyFromObject(job))
	if err != nil || preparing {
		g.mu.Unlock()
		return nil, false, err
	}
	return g.mu.Unlock, true, nil
}

func withLabel(labels map[string]string, key, value string) map[string]string {
	if labels == nil {
		labels = map[string]string{}
	}
	labels[key] = value
	return labels
}

// repositoryPreparing lists the repository's Jobs in all namespaces and
// reports whether one of them has not finished its init phase.
func repositoryPreparing(ctx context.Context, reader client.Reader, key string, self types.NamespacedName) (bool, error) {
	var jobs batchv1.JobList
	if err := reader.List(ctx, &jobs, client.MatchingLabels{repositoryLabel: key}); err != nil {
		return false, fmt.Errorf("list jobs of the repository: %w", err)
	}
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if client.ObjectKeyFromObject(job) == self || jobFinished(job) || !job.DeletionTimestamp.IsZero() ||
			(job.Spec.Suspend != nil && *job.Spec.Suspend) {
			continue
		}
		prepared, err := repositoryPrepared(ctx, reader, job)
		if err != nil {
			return false, err
		}
		if !prepared {
			return true, nil
		}
	}
	return false, nil
}

// repositoryPrepared reports whether any pod of job finished the init
// container successfully.
func repositoryPrepared(ctx context.Context, reader client.Reader, job *batchv1.Job) (bool, error) {
	for _, label := range []string{batchv1.JobNameLabel, "job-name"} {
		var pods corev1.PodList
		if err := reader.List(ctx, &pods, client.InNamespace(job.Namespace), client.MatchingLabels{label: job.Name}); err != nil {
			return false, fmt.Errorf("list pods of job %s/%s: %w", job.Namespace, job.Name, err)
		}
		for i := range pods.Items {
			// A pod left behind by an earlier Job of the same name proves nothing.
			if !metav1.IsControlledBy(&pods.Items[i], job) {
				continue
			}
			for _, status := range pods.Items[i].Status.InitContainerStatuses {
				terminated := status.State.Terminated
				if status.Name == repositoryInitContainer && terminated != nil && terminated.ExitCode == 0 {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
