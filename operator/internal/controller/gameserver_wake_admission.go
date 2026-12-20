package controller

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	wakeStartsName                   = "gameplane-wake-starts"
	wakeStartEpisodeAnnotation       = "gameplane.local/wake-start-episode"
	wakeStartParkedAnnotation        = "gameplane.local/wake-start-parked"
	wakeStartParkedForAnnotation     = "gameplane.local/wake-start-parked-for"
	wakeStartBlockedReasonAnnotation = "gameplane.local/wake-start-blocked-reason"
	wakeStartQualifiedAnnotation     = "gameplane.local/wake-start-qualified"
	wakeParkDraining                 = "draining"
	wakeParkRetry                    = 30 * time.Second
)

// reserveWakeStart atomically reserves this sleep episode before its wake token
// is acknowledged. Both writes survive operator restart. Losing a ConfigMap or
// GameServer resourceVersion race retries the entire decision.
func (r *GameServerReconciler) reserveWakeStart(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	key := client.ObjectKey{Namespace: r.WakeStartNamespace, Name: wakeStartsName}
	var starts corev1.ConfigMap
	err := r.APIReader.Get(ctx, key, &starts)
	if apierrors.IsNotFound(err) {
		var operator appsv1.Deployment
		if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: "gameplane-operator"}, &operator); err != nil {
			return false, fmt.Errorf("get owner for wake reservations: %w", err)
		}
		owner := metav1.NewControllerRef(&operator, appsv1.SchemeGroupVersion.WithKind("Deployment"))
		// The ledger can be garbage-collected after the Deployment is gone.
		// Blocking deletion would require permission to edit its finalizers.
		owner.BlockOwnerDeletion = nil
		starts.ObjectMeta = metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, OwnerReferences: []metav1.OwnerReference{*owner}}
		if err := r.Create(ctx, &starts); err != nil {
			if apierrors.IsAlreadyExists(err) {
				return false, nil
			}
			return false, fmt.Errorf("create wake reservations: %w", err)
		}
	} else if err != nil {
		return false, fmt.Errorf("get wake reservations: %w", err)
	}
	if !starts.DeletionTimestamp.IsZero() {
		return false, nil
	}
	if err := r.validateWakeLedgerOwner(ctx, &starts); err != nil {
		return false, err
	}
	uid := string(gs.UID)
	episode := gs.Namespace + "/" + gs.Name + "@" + gs.Annotations[IdleAsleepSinceAnnotation]
	// Read the request after the ledger. A stale pre-park admission can neither
	// consume a just-released slot nor clear a later episode's workload fence.
	var current gameplanev1alpha1.GameServer
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(gs), &current); err != nil {
		return false, err
	}
	if current.UID != gs.UID || current.ResourceVersion != gs.ResourceVersion || current.Annotations[wakeStartParkedAnnotation] == wakeParkDraining {
		return false, nil
	}
	if starts.Data[uid] == episode {
		return true, nil
	}
	if starts.Data == nil {
		starts.Data = map[string]string{}
	}
	// Search every occupied slot for completions before requesting a withdrawal.
	// Concurrent contenders choose the same candidate and race on its version.
	withdrawal := wakeWithdrawal{waiter: uid}
	if len(starts.Data) >= r.WakeStartLimit {
		for _, owner := range slices.Sorted(maps.Keys(starts.Data)) {
			inUse, err := r.wakeStartInUse(ctx, owner, starts.Data[owner], &withdrawal)
			if err != nil {
				return false, err
			}
			if !inUse {
				delete(starts.Data, owner)
			}
		}
	}
	if len(starts.Data) >= r.WakeStartLimit {
		if !withdrawal.inProgress && withdrawal.candidate != nil {
			gs := withdrawal.candidate
			base := gs.DeepCopy()
			if gs.Annotations == nil {
				gs.Annotations = map[string]string{}
			}
			gs.Annotations[wakeStartEpisodeAnnotation] = withdrawal.since
			gs.Annotations[IdleAsleepSinceAnnotation] = withdrawal.since
			gs.Annotations[wakeStartParkedAnnotation] = wakeParkDraining
			gs.Annotations[wakeStartParkedForAnnotation] = uid
			gs.Annotations[wakeStartBlockedReasonAnnotation] = withdrawal.reason
			delete(gs.Annotations, wakeStartQualifiedAnnotation)
			return false, r.Patch(ctx, gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
		}
		return false, nil
	}
	starts.Data[uid] = episode
	if err := r.Update(ctx, &starts); err != nil {
		return false, fmt.Errorf("reserve fleet wake capacity: %w", err)
	}
	return true, nil
}

type wakeWithdrawal struct {
	waiter     string
	candidate  *gameplanev1alpha1.GameServer
	reason     string
	since      string
	inProgress bool
}

func (r *GameServerReconciler) wakeStartInUse(ctx context.Context, uid, episode string, withdrawal *wakeWithdrawal) (bool, error) {
	target, since, ok := strings.Cut(episode, "@")
	namespace, name, named := strings.Cut(target, "/")
	if !ok || !named || namespace == "" || name == "" || since == "" {
		return false, fmt.Errorf("invalid wake reservation for UID %s in %s/%s", uid, r.WakeStartNamespace, wakeStartsName)
	}
	key := client.ObjectKey{Namespace: namespace, Name: name}
	var owner gameplanev1alpha1.GameServer
	if err := r.APIReader.Get(ctx, key, &owner); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if string(owner.UID) != uid {
		return false, nil
	}
	stopping := owner.Spec.Suspend || !owner.DeletionTimestamp.IsZero()
	if parked := owner.Annotations[wakeStartParkedAnnotation]; parked != "" && owner.Annotations[wakeStartEpisodeAnnotation] == since && !stopping {
		if parked == wakeParkDraining {
			drained, err := r.parkedWakeDrained(ctx, &owner)
			if !drained && owner.Annotations[wakeStartParkedForAnnotation] == withdrawal.waiter {
				withdrawal.inProgress = true
			}
			return !drained, err
		}
		// A retry timestamp is written only after removing the old reservation.
		// A slot present now belongs to the next admit/ack transaction.
		return true, nil
	}
	if asleep := owner.Annotations[IdleAsleepSinceAnnotation]; asleep != "" && (!stopping || owner.Annotations[wakeStartEpisodeAnnotation] != since) {
		// Between the reservation and the wake patch, the episode itself owns
		// the slot. A concurrent takeover of the lifecycle changes the GS
		// resourceVersion, fencing any outstanding wake patch.
		_, held, err := lifecycleOwner(&owner)
		if err != nil || held || asleep != since || owner.Spec.Suspend || !owner.DeletionTimestamp.IsZero() || owner.Spec.Idle == nil || !owner.Spec.Idle.Enabled {
			return false, err
		}
		if tokenPending(&owner, IdleWakeRequestedAnnotation, IdleWakeCompletedAnnotation) {
			return true, nil
		}
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			return false, err
		}
		// A withdrawn request cannot strand a slot. A due prewarm window
		// still owns it; an invalidated schedule cannot start the game.
		due, _, windowErr := wakeWindowDue(owner.Spec.Idle.WakeWindows, t, time.Now())
		return due && windowErr == nil, nil
	}
	var ss appsv1.StatefulSet
	if err := r.APIReader.Get(ctx, key, &ss); err != nil {
		if apierrors.IsNotFound(err) {
			if stopping {
				return true, nil
			} // Wait for an observed stopped workload or removal of the owner.
			return owner.Annotations[wakeStartEpisodeAnnotation] != "" || owner.Status.Phase != gameplanev1alpha1.GameServerPhaseFailed, nil
		}
		return false, err
	}
	// A deleting owner still occupies its slot until its workload drains.
	if !hasSoleController(&ss, &owner, "GameServer") {
		return false, fmt.Errorf("StatefulSet %s does not belong to wake reservation %s", key, uid)
	}
	if ss.Status.ObservedGeneration < ss.Generation {
		return true, nil
	}
	if stopping {
		if ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 || ss.Status.Replicas != 0 {
			return true, nil
		}
		return r.wakePodExists(ctx, &owner)
	}
	_, held, err := lifecycleOwner(&owner)
	if err != nil {
		return true, err
	}
	if !held && withdrawal.candidate == nil && owner.Spec.Idle != nil && owner.Spec.Idle.Enabled && !pendingWipe(&owner) && !tokenPending(&owner, RestartRequestedAnnotation, RestartCompletedAnnotation) {
		blocked, err := r.blockedWakeStart(ctx, &owner, &ss)
		if err != nil {
			return true, err
		}
		if blocked != "" {
			withdrawal.candidate, withdrawal.since, withdrawal.reason = &owner, since, blocked
			return true, nil
		}
	}
	if owner.Annotations[wakeStartEpisodeAnnotation] == "" {
		// An already-acknowledged wake on upgrade may have no qualifying
		// signal. Finish just that legacy episode under its previous contract.
		configured, err := gameStartupSignalConfigured(ctx, r.APIReader, &owner)
		if err != nil {
			return true, err
		}
		if !configured {
			return ss.Spec.Replicas == nil || *ss.Spec.Replicas == 0 || ss.Status.ReadyReplicas == 0, nil
		}
	}
	started, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return true, err
	}
	ready, err := qualifiedGameStartup(ctx, r.APIReader, &owner, started)
	return !ready, err
}

// Only the scheduler can declare an unbound game Pod unplaceable. A slow
// startup, missing heartbeat or image pull on an assigned node keeps its slot.
func (r *GameServerReconciler) blockedWakeStart(ctx context.Context, gs *gameplanev1alpha1.GameServer, ss *appsv1.StatefulSet) (string, error) {
	var pod corev1.Pod
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod)
	if apierrors.IsNotFound(err) {
		return r.wakeHostportBlocked(ctx, gs)
	}
	if err != nil {
		return "", err
	}
	if !soleWorkloadController(&pod, ss, "StatefulSet") || !pod.DeletionTimestamp.IsZero() || pod.Spec.NodeName != "" || pod.Status.Phase != corev1.PodPending {
		return "", nil
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
			return c.Reason + ": " + c.Message, nil
		}
	}
	return "", nil
}

func (r *GameServerReconciler) wakeHostportBlocked(ctx context.Context, gs *gameplanev1alpha1.GameServer) (string, error) {
	if gs.Spec.Networking.Expose != "Hostport" || gs.Annotations[hostportNodeAnnotation] == "" {
		return "", nil
	}
	node, err := r.hostportEndpointNode(ctx, gs)
	if err != nil {
		return "", err
	}
	if node == nil || !hostportNodeReady(node) || node.Spec.Unschedulable {
		return "recorded Hostport endpoint node is unavailable", nil
	}
	return "", nil
}

// A positive replica write that predates parking must conflict on the stamped
// StatefulSet resourceVersion. An absent workload cannot fence a stale Create.
func (r *GameServerReconciler) parkedWakeDrained(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	var ss appsv1.StatefulSet
	key := client.ObjectKeyFromObject(gs)
	if err := r.APIReader.Get(ctx, key, &ss); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if !currentServerWorkload(&ss, gs) || ss.Annotations[wakeStartParkedAnnotation] != gs.Annotations[wakeStartEpisodeAnnotation] ||
		ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 || ss.Status.ObservedGeneration < ss.Generation || ss.Status.Replicas != 0 {
		return false, nil
	}
	// GameServer StatefulSets have exactly one ordinal. Include even a
	// terminating or same-name replacement Pod in the drain barrier.
	exists, err := r.wakePodExists(ctx, gs)
	return !exists, err
}

func (r *GameServerReconciler) wakePodExists(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	var pod corev1.Pod
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod)
	return err == nil, client.IgnoreNotFound(err)
}

func (r *GameServerReconciler) validateWakeLedgerOwner(ctx context.Context, starts *corev1.ConfigMap) error {
	ref := metav1.GetControllerOf(starts)
	if ref == nil || ref.UID == "" || ref.APIVersion != appsv1.SchemeGroupVersion.String() || ref.Kind != "Deployment" || ref.Name != "gameplane-operator" {
		return fmt.Errorf("refusing foreign wake reservation ConfigMap %s/%s", starts.Namespace, starts.Name)
	}
	var operator appsv1.Deployment
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: starts.Namespace, Name: ref.Name}, &operator); err != nil {
		return err
	}
	if operator.UID != ref.UID || !operator.DeletionTimestamp.IsZero() {
		return fmt.Errorf("wake reservation owner Deployment was replaced or is deleting")
	}
	return nil
}

func (r *GameServerReconciler) finishWakeParking(ctx context.Context, gs *gameplanev1alpha1.GameServer, now time.Time) error {
	drained, err := r.parkedWakeDrained(ctx, gs)
	if err != nil || !drained {
		return err
	}
	if err := r.releaseWakeSlot(ctx, gs); err != nil {
		return err
	}
	base := gs.DeepCopy()
	gs.Annotations[wakeStartParkedAnnotation] = now.Add(wakeParkRetry).Format(time.RFC3339Nano)
	return r.Patch(ctx, gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
}

func (r *GameServerReconciler) releaseWakeSlot(ctx context.Context, gs *gameplanev1alpha1.GameServer) error {
	var ledger corev1.ConfigMap
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: r.WakeStartNamespace, Name: wakeStartsName}, &ledger)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err == nil {
		if !ledger.DeletionTimestamp.IsZero() {
			return fmt.Errorf("wake reservation ConfigMap is deleting")
		}
		if err := r.validateWakeLedgerOwner(ctx, &ledger); err != nil {
			return err
		}
	}
	uid := string(gs.UID)
	episode := gs.Namespace + "/" + gs.Name + "@" + gs.Annotations[wakeStartEpisodeAnnotation]
	if ledger.Data[uid] == episode {
		// Confirm the same park after reading the ledger. A delayed reconciler
		// must not delete the new slot acquired after the retry interval.
		var live gameplanev1alpha1.GameServer
		if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
			return err
		}
		if live.ResourceVersion != gs.ResourceVersion {
			return fmt.Errorf("GameServer changed before wake slot release")
		}
		delete(ledger.Data, uid)
		if err := r.Update(ctx, &ledger); err != nil {
			return err
		}
	}
	return nil
}
