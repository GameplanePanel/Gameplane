package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const wakeParkStrategyAnnotation = "gameplane.local/wake-start-original-strategy"
const wakeParkSchedulingGate = "gameplane.local/wake-start-withdrawing"

func wakeSchedulingGate(gate corev1.PodSchedulingGate) bool {
	return gate.Name == wakeParkSchedulingGate
}

// The parking decision and Pod binding are writes to different objects. Keep
// the slot while protecting replacements, then race the scheduler on the same
// Pod resourceVersion. A Pod that wins binding keeps running under its slot.
func (r *GameServerReconciler) parkWakeWorkload(ctx context.Context, gs *gameplanev1alpha1.GameServer, ss *appsv1.StatefulSet) error {
	if ss.Spec.Replicas != nil && *ss.Spec.Replicas == 0 {
		return nil
	}
	if ss.Annotations[wakeParkStrategyAnnotation] == "" {
		strategy, err := json.Marshal(ss.Spec.UpdateStrategy)
		if err != nil {
			return err
		}
		ss.Annotations[wakeParkStrategyAnnotation] = string(strategy)
	}
	if ss.Spec.UpdateStrategy.Type != appsv1.OnDeleteStatefulSetStrategyType || !slices.ContainsFunc(ss.Spec.Template.Spec.SchedulingGates, wakeSchedulingGate) {
		ss.Spec.UpdateStrategy = appsv1.StatefulSetUpdateStrategy{Type: appsv1.OnDeleteStatefulSetStrategyType}
		if !slices.ContainsFunc(ss.Spec.Template.Spec.SchedulingGates, wakeSchedulingGate) {
			ss.Spec.Template.Spec.SchedulingGates = append(ss.Spec.Template.Spec.SchedulingGates, corev1.PodSchedulingGate{Name: wakeParkSchedulingGate})
		}
		return nil
	}
	if ss.Status.ObservedGeneration < ss.Generation {
		return nil
	}
	var pod corev1.Pod
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod)
	if apierrors.IsNotFound(err) {
		ss.Spec.Replicas = ptr.To(int32(0))
		return nil
	}
	if err != nil {
		return err
	}
	if !metav1.IsControlledBy(&pod, ss) || pod.UID == "" {
		return fmt.Errorf("cannot withdraw wake: Pod %s/%s has an unexpected owner", pod.Namespace, pod.Name)
	}
	if !pod.DeletionTimestamp.IsZero() {
		return nil
	}
	if pod.Spec.NodeName != "" || (pod.Status.Phase != corev1.PodPending && pod.Status.Phase != "") {
		base := gs.DeepCopy()
		delete(gs.Annotations, wakeStartParkedAnnotation)
		delete(gs.Annotations, wakeStartParkedForAnnotation)
		delete(gs.Annotations, wakeStartBlockedReasonAnnotation)
		delete(gs.Annotations, IdleAsleepSinceAnnotation)
		return r.Patch(ctx, gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
	}
	if slices.ContainsFunc(pod.Spec.SchedulingGates, wakeSchedulingGate) {
		ss.Spec.Replicas = ptr.To(int32(0))
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, &pod, client.Preconditions{UID: &pod.UID, ResourceVersion: &pod.ResourceVersion}))
}

func clearWakeParkFence(ss *appsv1.StatefulSet) error {
	if raw := ss.Annotations[wakeParkStrategyAnnotation]; raw != "" {
		var strategy appsv1.StatefulSetUpdateStrategy
		if err := json.Unmarshal([]byte(raw), &strategy); err != nil {
			return fmt.Errorf("decode parked StatefulSet update strategy: %w", err)
		}
		ss.Spec.UpdateStrategy = strategy
		ss.Spec.Template.Spec.SchedulingGates = slices.DeleteFunc(ss.Spec.Template.Spec.SchedulingGates, wakeSchedulingGate)
		delete(ss.Annotations, wakeParkStrategyAnnotation)
	}
	delete(ss.Annotations, wakeStartParkedAnnotation)
	return nil
}
