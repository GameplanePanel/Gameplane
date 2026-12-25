package controller

import (
	"context"
	"errors"
	"maps"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	podRecoveryKind         = "PodRecovery"
	evictionRetry           = 5 * time.Second
	evictionRetryAnnotation = "operations.gameplane.local/eviction-retry-after"
)

// OrderedReady can wait indefinitely for an ordinal that never becomes ready,
// so a corrected template would not reach it.
// Admit eviction through the same GameServer resourceVersion CAS as backups
// and restores. The owner identifies the exact old pod across leader changes.
func (r *GameServerReconciler) recoverObsoleteFailedPod(ctx context.Context, gs *gp.GameServer) (time.Duration, error) {
	if _, held, err := lifecycleOwner(gs); held || err != nil || !recoveryPowerAllows(gs) {
		return 0, err
	}
	if retry, err := time.Parse(time.RFC3339Nano, gs.Annotations[evictionRetryAnnotation]); err == nil {
		if wait := time.Until(retry); wait > 0 && wait <= evictionRetry {
			return wait, nil
		}
	}
	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	if ok, err := r.failedOrdinal(ctx, gs, &pod); err != nil || !ok {
		return 0, err
	}
	want := lifecycleIdentity{Kind: podRecoveryKind, Name: gs.Name, UID: gs.UID, TargetUID: gs.UID, Generation: gs.Generation, Token: string(pod.UID)}
	next := gs.DeepCopy()
	claimed, err := claimLifecycleOperation(ctx, r.Client, r.wipeReader(), next, want, r.OperationQuiescer)
	if err != nil || !claimed {
		return 0, err
	}
	observeEvictionWrite(gs, next)
	return r.resumeFailedPodEviction(ctx, gs, want)
}

// Keep the CAS base current across the controller's own lifecycle writes.
// A refresh with a different heartbeat, desired spec or unrelated metadata
// cannot authorize later writes based on this pass's earlier observations.
func observeEvictionWrite(gs, next *gp.GameServer) {
	if next.UID != gs.UID || next.DeletionTimestamp != nil || next.Generation != gs.Generation ||
		!apiequality.Semantic.DeepEqual(gs.Spec, next.Spec) || !apiequality.Semantic.DeepEqual(gs.Status, next.Status) ||
		!maps.Equal(gs.Labels, next.Labels) {
		return
	}
	annotations := maps.Clone(gs.Annotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	for _, key := range []string{lifecycleOperationAnnotation, evictionRetryAnnotation} {
		if value, ok := next.Annotations[key]; ok {
			annotations[key] = value
		} else {
			delete(annotations, key)
		}
	}
	if maps.Equal(annotations, next.Annotations) {
		gs.Annotations, gs.ResourceVersion = annotations, next.ResourceVersion
	}
}

func recoveryPowerAllows(gs *gp.GameServer) bool {
	return gs.DeletionTimestamp.IsZero() && !gs.Spec.Suspend && gs.Annotations[stopRequestedAtAnnotation] == "" &&
		gs.Annotations[IdleAsleepSinceAnnotation] == "" && !pendingWipe(gs) && !tokenPending(gs, RestartRequestedAnnotation, RestartCompletedAnnotation)
}

// modpackChangeApplying reports that a modpack change waits for the pod to
// roll onto the new template.
func modpackChangeApplying(gs *gp.GameServer) bool {
	return gs.Status.Modpack != nil && gs.Status.Modpack.Phase == gp.ModpackPhaseApplying
}

// gameServedSinceStart reports that the game container is ready, or was ready
// at some point since it last started. The pod's Ready condition only turns
// False after the container start when the pod was Ready in between, so a
// later transition marks a server that players may still be using.
func gameServedSinceStart(pod *corev1.Pod) bool {
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.Name != gameContainerName {
			continue
		}
		if cs.Ready {
			return true
		}
		if cs.State.Running == nil {
			return false
		}
		for _, c := range pod.Status.Conditions {
			if c.Type == corev1.PodReady {
				return c.LastTransitionTime.After(cs.State.Running.StartedAt.Time)
			}
		}
		return false
	}
	return false
}

func (r *GameServerReconciler) failedOrdinal(ctx context.Context, gs *gp.GameServer, pod *corev1.Pod) (bool, error) {
	rev := pod.Labels[appsv1.StatefulSetRevisionLabel]
	if rev == "" || pod.UID == "" || pod.ResourceVersion == "" || !pod.DeletionTimestamp.IsZero() || podReady(pod) {
		return false, nil
	}
	// An outdated pod that never became ready is replaced whatever its
	// container state: a crashing server is Running for most of each cycle
	// while it installs, and one that hangs never crashes at all. Finishing
	// the start gains nothing, because the StatefulSet replaces the pod as
	// soon as it is ready. A game that was ready since its container started
	// may only be failing a probe, so it is left to recover unless it failed
	// or a modpack change waits for the new template.
	if _, _, failed := startupFailure(pod); !failed && !modpackChangeApplying(gs) && gameServedSinceStart(pod) {
		return false, nil
	}
	var ss appsv1.StatefulSet
	if err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if ss.UID == "" || !soleWorkloadController(pod, &ss, "StatefulSet") || !currentServerWorkload(&ss, gs) ||
		ss.Spec.Replicas == nil || *ss.Spec.Replicas != 1 || ss.Generation < 1 || ss.Status.ObservedGeneration != ss.Generation ||
		ss.Status.UpdateRevision == "" || ss.Status.UpdateRevision == rev {
		return false, nil
	}
	strategy := ss.Spec.UpdateStrategy
	if strategy.Type != appsv1.RollingUpdateStatefulSetStrategyType || (strategy.RollingUpdate != nil && strategy.RollingUpdate.Partition != nil && *strategy.RollingUpdate.Partition > 0) ||
		(ss.Spec.Ordinals != nil && ss.Spec.Ordinals.Start != 0) {
		return false, nil
	}
	if value := ss.Annotations[lifecycleOperationAnnotation]; value != "" && value != gs.Annotations[lifecycleOperationAnnotation] {
		return false, nil
	}
	for _, key := range []string{backupGuardAnnotation, restoreGuardAnnotation, wipeGuardAnnotation, hostportStopFenceAnnotation} {
		if ss.Annotations[key] != "" {
			return false, nil
		}
	}
	return true, nil
}

func (r *GameServerReconciler) resumeFailedPodEviction(ctx context.Context, gs *gp.GameServer, want lifecycleIdentity) (time.Duration, error) {
	reader := r.wipeReader()
	var live gp.GameServer
	if err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	op, held, err := lifecycleOwner(&live)
	if err != nil || !held || !sameLifecycleOwner(op.lifecycleIdentity, want) {
		return 0, err
	}
	release := func(retry bool) error {
		if err := clearLifecycleOperation(ctx, r.Client, reader, &live, want); err != nil {
			return err
		}
		delete(live.Annotations, evictionRetryAnnotation)
		if retry {
			// Release a refused request for other owners. The metadata update
			// itself wakes the controller; persist the delay to avoid a hot loop.
			live.Annotations[evictionRetryAnnotation] = time.Now().Add(evictionRetry).UTC().Format(time.RFC3339Nano)
		}
		if err := r.Update(ctx, &live); err != nil {
			return err
		}
		observeEvictionWrite(gs, &live)
		return nil
	}
	var pod corev1.Pod
	err = reader.Get(ctx, client.ObjectKey{Namespace: live.Namespace, Name: live.Name + "-0"}, &pod)
	if apierrors.IsNotFound(err) || (err == nil && string(pod.UID) != want.Token) {
		return 0, release(false)
	}
	if err != nil {
		return 0, err
	}
	// An accepted eviction may still be saving during its termination grace.
	// Keep the shared owner until this UID has left, including after a restart.
	if !pod.DeletionTimestamp.IsZero() {
		return evictionRetry, nil
	}
	if live.Generation != want.Generation || !recoveryPowerAllows(&live) {
		return 0, release(false)
	}
	ok, err := r.failedOrdinal(ctx, &live, &pod)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, release(false)
	}
	preconditions := metav1.Preconditions{UID: &pod.UID, ResourceVersion: &pod.ResourceVersion}
	eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace}, DeleteOptions: &metav1.DeleteOptions{Preconditions: &preconditions}}
	err = r.SubResource("eviction").Create(ctx, &pod, eviction)
	switch {
	case err == nil:
		return evictionRetry, nil
	case apierrors.IsNotFound(err):
		return 0, release(false)
	case apierrors.IsTooManyRequests(err) || apierrors.IsConflict(err):
		return evictionRetry, release(true)
	case apierrors.IsForbidden(err) || apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsMethodNotSupported(err):
		return 0, errors.Join(err, release(true))
	default:
		// An indeterminate transport result can represent an accepted request.
		// Leave the owner in place and re-read the exact pod on the next pass.
		return 0, err
	}
}
