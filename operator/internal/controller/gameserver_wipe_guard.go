package controller

import (
	"context"
	"fmt"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	wipeGuardAnnotation   = "gameplane.local/wipe-owner"
	wipeSuccessAnnotation = "gameplane.local/wipe-succeeded"
	wipeUIDLabel          = "gameplane.local/wipe-server-uid"
	wipeDrainPoll         = 5 * time.Second
	wipeOrphanGuard       = "orphaned-worker"
)

func pendingWipe(gs *gameplanev1alpha1.GameServer) bool {
	return gs.Annotations[WipeRequestedAnnotation] != "" && gs.Annotations[WipeRequestedAnnotation] != gs.Annotations[WipeCompletedAnnotation]
}

type wipeWorkerState struct {
	job      *batchv1.Job
	jobs     []*batchv1.Job
	livePods bool
	busy     bool
	legacy   bool
	token    string
	server   client.ObjectKey
	uid      types.UID
	version  string
	observed bool
}

// Inventory reuse is scoped to one reconcile and the exact GameServer version
// observed before listing workers. A live guard read remains mandatory before
// workload writes; a changed version requires a fresh inventory before resume.
func (s *wipeWorkerState) matches(gs *gameplanev1alpha1.GameServer) bool {
	return s.observed && s.server == client.ObjectKeyFromObject(gs) && s.uid == gs.UID && s.version == gs.ResourceVersion
}

// Preserve uncached orphan detection but avoid repeating it for an unchanged
// live GameServer. Callers must discard this inventory after the reconcile.
// A worker from before the UID label existed can only be found by listing
// every Pod in the namespace. This operator process does that once per
// namespace and remembers which wipe Jobs had such Pods or could still make
// one (wipeLegacyScan). A server with none lists its labeled workers only:
// every wipe Job this operator creates labels its Pods, and a Job that does
// not is seen by name, so no unlabeled worker can appear unnoticed later. A server with one keeps
// listing every Pod until a list finds none.
func (r *GameServerReconciler) loadWipeWorkers(ctx context.Context, gs *gameplanev1alpha1.GameServer, state *wipeWorkerState) error {
	if state.matches(gs) {
		return nil
	}
	key := client.ObjectKeyFromObject(gs)
	checked, known := r.wipeLegacyChecked.Load(key)
	labeledOnly := known && gs.UID != "" && checked == gs.UID
	scan := r.wipeLegacyScan(gs.Namespace)
	var seen func([]corev1.Pod)
	if !known && gs.UID != "" {
		scan.mu.Lock()
		if scan.done {
			labeledOnly = !scan.jobs[gs.Name+"-wipe"]
			scan.mu.Unlock()
		} else {
			// Servers that wait here use the result instead of listing again.
			defer scan.mu.Unlock()
			// Jobs first: a Job listed here that makes its Pod later is known.
			var jobs batchv1.JobList
			if err := r.wipeReader().List(ctx, &jobs, client.InNamespace(gs.Namespace)); err != nil {
				return err
			}
			seen = func(pods []corev1.Pod) { scan.record(pods, jobs.Items) }
		}
	}
	var err error
	*state, err = inventoryWipeWorkers(ctx, r.wipeReader(), gs, labeledOnly, seen)
	if err != nil {
		return err
	}
	if !state.legacy {
		r.wipeLegacyChecked.Store(key, gs.UID)
		return nil
	}
	r.wipeLegacyChecked.Delete(key)
	if seen == nil {
		// The namespace list may be older than this worker.
		scan.mu.Lock()
		defer scan.mu.Unlock()
	}
	if scan.done {
		scan.jobs[gs.Name+"-wipe"] = true
	}
	return nil
}

// namespaceLegacyScan is the result of one list of every Job and Pod in a
// namespace: the names of the Jobs that can have a Pod without a server UID
// label, because they control one or because their Pod template has none.
type namespaceLegacyScan struct {
	mu   sync.Mutex
	done bool
	jobs map[string]bool
}

func (r *GameServerReconciler) wipeLegacyScan(namespace string) *namespaceLegacyScan {
	fresh := &namespaceLegacyScan{}
	stored, _ := r.wipeLegacyScans.LoadOrStore(namespace, fresh)
	if scan, ok := stored.(*namespaceLegacyScan); ok {
		return scan
	}
	// Only this function stores into the map, so this is not reached.
	return fresh
}

// record is called with mu held, with every Pod and Job of the namespace.
func (s *namespaceLegacyScan) record(pods []corev1.Pod, jobs []batchv1.Job) {
	s.jobs = map[string]bool{}
	for i := range jobs {
		if jobs[i].Spec.Template.Labels[wipeUIDLabel] == "" {
			s.jobs[jobs[i].Name] = true
		}
	}
	for i := range pods {
		if owner := metav1.GetControllerOf(&pods[i]); owner != nil && owner.Kind == "Job" && pods[i].Labels[wipeUIDLabel] == "" {
			s.jobs[owner.Name] = true
		}
	}
	s.done = true
}

// Direct lifecycle callers get an isolated inventory; the main reconcile passes
// its own shared state through acquisition, workload fencing and wipe handling.
func wipeInventory(supplied []*wipeWorkerState) *wipeWorkerState {
	if len(supplied) != 0 && supplied[0] != nil {
		return supplied[0]
	}
	return &wipeWorkerState{}
}

// A failure condition is not token-bound: annotation-only replacement requests
// can retain it. Drop the drain timer only with the current owned failed Job
// and a drained inventory; cancellation, success cleanup and unknown reads
// must keep their retry. The authoritative wipe step reports inventory errors.
func (r *GameServerReconciler) settledWipeFailure(ctx context.Context, gs *gameplanev1alpha1.GameServer, state *wipeWorkerState) bool {
	condition := meta.FindStatusCondition(gs.Status.Conditions, gameplanev1alpha1.GameServerConditionDataWipe)
	guard := gs.Annotations[wipeGuardAnnotation]
	if condition == nil || condition.Status != metav1.ConditionFalse || condition.Reason != "JobFailed" ||
		guard == "" || guard != gs.Annotations[WipeRequestedAnnotation] || !pendingWipe(gs) ||
		gs.Annotations[wipeSuccessAnnotation] != "" || gs.Annotations[restoreGuardAnnotation] != "" {
		return false
	}
	if err := r.loadWipeWorkers(ctx, gs, state); err != nil {
		return false
	}
	job := state.job
	return !state.busy && job != nil && hasSoleController(job, gs, "GameServer") &&
		job.Labels[wipeTokenLabel] == guard && job.Status.Succeeded == 0 && jobPermanentlyFailed(job)
}

// Inventory bypasses the cache and keeps terminating/orphan pods visible after
// foreground Job deletion. Labels identify new workers; legacy pods use the
// owned Job UID, or conservatively the fixed Job owner name and target PVC.
// A replacement Job at the same name must not hide old legacy worker pods.
// Labels never authorize deleting a Job.
// labeledOnly skips the search for legacy pods. It is ignored while the
// fixed-name Job creates pods without this server's UID label.
func wipeWorkers(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer, labeledOnly bool) (wipeWorkerState, error) {
	return inventoryWipeWorkers(ctx, reader, gs, labeledOnly, nil)
}

// seen, when set, receives the Pods of a list of the whole namespace.
func inventoryWipeWorkers(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer, labeledOnly bool, seen func([]corev1.Pod)) (wipeWorkerState, error) {
	state := wipeWorkerState{}
	var job batchv1.Job
	err := reader.Get(ctx, types.NamespacedName{Namespace: gs.Namespace, Name: gs.Name + "-wipe"}, &job)
	if err != nil && !apierrors.IsNotFound(err) {
		return state, err
	}
	ownedUIDs := map[types.UID]bool{}
	if err == nil {
		state.job = &job
		state.legacy = job.Spec.Template.Labels[wipeUIDLabel] != string(gs.UID)
	}
	if state.job != nil && hasSoleController(&job, gs, "GameServer") {
		state.jobs = append(state.jobs, &job)
		if job.UID != "" {
			ownedUIDs[job.UID] = true
		}
		if state.token == "" {
			state.token = job.Labels[wipeTokenLabel]
		}
		if !job.DeletionTimestamp.IsZero() || job.Status.Active > 0 || (job.Status.Succeeded == 0 && !jobPermanentlyFailed(&job)) {
			state.busy = true
		}
	}
	var pods corev1.PodList
	// A legacy pod can outlive its Job without carrying a guard or UID label.
	// Restricting this list by labels (even when the Job is absent) would hide
	// that writer on operator restart and permit a premature workload start.
	opts := []client.ListOption{client.InNamespace(gs.Namespace)}
	labeledOnly = labeledOnly && !state.legacy
	if labeledOnly {
		opts = append(opts, client.MatchingLabels{wipeUIDLabel: string(gs.UID)})
	}
	if err := reader.List(ctx, &pods, opts...); err != nil {
		return state, err
	}
	if seen != nil && !labeledOnly {
		seen(pods.Items)
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		owned := gs.UID != "" && pod.Labels[wipeUIDLabel] == string(gs.UID)
		if !owned && owner != nil && owner.Kind == "Job" {
			owned = ownedUIDs[owner.UID] || (owner.Name == gs.Name+"-wipe" && pod.Labels[wipeUIDLabel] == "" && podMountsRestoreTarget(pod, gs.Name))
			// A finished legacy pod counts too: it is live again while terminating.
			state.legacy = state.legacy || owned
		}
		if owned && liveRestorePod(pod) {
			state.livePods, state.busy = true, true
			if state.token == "" {
				state.token = pod.Labels[wipeTokenLabel]
			}
		}
	}
	state.server, state.uid, state.version, state.observed = client.ObjectKeyFromObject(gs), gs.UID, gs.ResourceVersion, true
	return state, nil
}

func (r *GameServerReconciler) wipeReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// Called before workload mutation as well as before wipe side effects. Recovery
// from a legacy Job-only/orphan state must fence a start after operator restart.
// The resourceVersion Update arbitrates with restore claims and API writes.
// Supplied inventory belongs to this reconcile only; acquisition still uses a
// fresh GameServer read and cannot reuse observations from a different version.
func (r *GameServerReconciler) ensureWipeGuard(ctx context.Context, gs *gameplanev1alpha1.GameServer, inventory ...*wipeWorkerState) (changed bool, err error) {
	var live gameplanev1alpha1.GameServer
	if err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
		return false, err
	}
	if live.UID != gs.UID {
		return false, fmt.Errorf("GameServer changed identity before wipe acquisition")
	}
	*gs = live
	if token := gs.Annotations[wipeGuardAnnotation]; token != "" {
		_, err := claimLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, wipeLifecycleIdentity(gs, token), r.OperationQuiescer)
		// Existing ownership must not skip workload reconciliation: orphaned
		// Restore recovery may need it to scale down the initial startup pod.
		// reconcileWipe separately blocks cleanup and launch until recovery ends.
		return false, err
	}
	state := wipeInventory(inventory)
	if err := r.loadWipeWorkers(ctx, gs, state); err != nil {
		return false, err
	}
	needsGuard := pendingWipe(gs) || state.busy
	for _, job := range state.jobs {
		// An acknowledged, drained success can be removed without reacquiring.
		if job.Status.Succeeded == 0 || job.Labels[wipeTokenLabel] != gs.Annotations[WipeCompletedAnnotation] {
			needsGuard = true
		}
	}
	if !needsGuard {
		return false, nil
	}
	token := state.token
	if token == "" && pendingWipe(gs) && !state.busy && len(state.jobs) == 0 {
		token = gs.Annotations[WipeRequestedAnnotation]
	}
	if token == "" {
		token = wipeOrphanGuard
	}
	_, err = claimLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, wipeLifecycleIdentity(gs, token), r.OperationQuiescer)
	return err == nil && gs.Annotations[wipeGuardAnnotation] == token, err
}

// wipeLifecycleReady requires the durable owner, not just its compatibility
// guard. Pending predecessors still own cleanup obligations and cannot be
// discarded by wipe completion, cancellation, replacement, or a new worker.
func wipeLifecycleReady(gs *gameplanev1alpha1.GameServer, token string) (bool, error) {
	if gs.Annotations[lifecycleOperationAnnotation] == "" {
		return false, nil
	}
	op, held, err := lifecycleOwner(gs)
	if err != nil {
		return false, err
	}
	return held && sameLifecycleOwner(op.lifecycleIdentity, wipeLifecycleIdentity(gs, token)) && len(op.Recovery) == 0, nil
}

// Stamp the owned workload with a checked write before workers launch. A stale
// workload update then conflicts, while callbacks reading the fence stay at 0.
func (r *GameServerReconciler) wipeTargetStopped(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	var ss appsv1.StatefulSet
	err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &ss)
	if apierrors.IsNotFound(err) {
		// An absent workload cannot fence an in-flight Create.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !currentServerWorkload(&ss, gs) {
		return false, fmt.Errorf("wipe target StatefulSet is not controlled by this GameServer")
	}
	// The workload reconciler owns graceful scale-down, including while game
	// placement is rejected. Fencing the stopped workload must not bypass it.
	if ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 {
		return false, nil
	}
	if ss.Annotations[wipeGuardAnnotation] != gs.Annotations[wipeGuardAnnotation] {
		if ss.Annotations == nil {
			ss.Annotations = make(map[string]string)
		}
		ss.Annotations[wipeGuardAnnotation] = gs.Annotations[wipeGuardAnnotation]
		return false, r.Update(ctx, &ss)
	}
	if ss.Status.Replicas != 0 || ss.Status.ObservedGeneration < ss.Generation {
		return false, nil
	}
	var pods corev1.PodList
	if err := r.wipeReader().List(ctx, &pods, client.InNamespace(gs.Namespace)); err != nil {
		return false, err
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if !liveRestorePod(pod) {
			continue
		}
		owner := metav1.GetControllerOf(pod)
		if pod.Name == gs.Name+"-0" || podMountsRestoreTarget(pod, gs.Name) || (owner != nil && ((owner.Kind == "StatefulSet" && owner.Name == gs.Name) || (owner.Kind == "GameServer" && owner.UID == gs.UID))) {
			return false, nil
		}
	}
	var jobs batchv1.JobList
	if err := r.wipeReader().List(ctx, &jobs, client.InNamespace(gs.Namespace)); err != nil {
		return false, err
	}
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if !job.DeletionTimestamp.IsZero() || job.Status.Active > 0 || (job.Status.Succeeded == 0 && !jobPermanentlyFailed(job)) {
			if podMountsRestoreTarget(&corev1.Pod{Spec: job.Spec.Template.Spec}, gs.Name) {
				return false, nil
			}
		}
	}
	return true, nil
}

// Clear the matching workload marker while the GameServer still holds its
// guard. Callbacks always read the live guard, closing a release-conflict gap.
func (r *GameServerReconciler) clearWipeWorkloadGuard(ctx context.Context, gs *gameplanev1alpha1.GameServer, token string) error {
	var ss appsv1.StatefulSet
	err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &ss)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if currentServerWorkload(&ss, gs) && ss.Annotations[wipeGuardAnnotation] == token {
		delete(ss.Annotations, wipeGuardAnnotation)
		return r.Update(ctx, &ss)
	}
	return nil
}

// releaseWipeGuard requires the caller to have observed all workers drained.
// Success acknowledges the current token using durable success proof; cancellation
// preserves power intent or transfers ownership to a newer pending request.
func (r *GameServerReconciler) releaseWipeGuard(ctx context.Context, gs *gameplanev1alpha1.GameServer, token string, success bool) error {
	var live gameplanev1alpha1.GameServer
	if err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
		return client.IgnoreNotFound(err)
	}
	if live.UID != gs.UID || live.Annotations[wipeGuardAnnotation] != token || live.Annotations[restoreGuardAnnotation] != "" {
		return nil
	}
	if success && (live.Annotations[WipeRequestedAnnotation] != token || !pendingWipe(&live)) {
		return nil
	}
	if success && live.Annotations[wipeSuccessAnnotation] != token {
		return nil
	}
	if err := r.clearWipeWorkloadGuard(ctx, &live, token); err != nil {
		return err
	}
	if err := clearLifecycleOperation(ctx, r.Client, r.wipeReader(), &live, wipeLifecycleIdentity(&live, token)); err != nil {
		return err
	}
	if success {
		live.Annotations[WipeCompletedAnnotation] = token
		live.Spec.Suspend = false
		delete(live.Annotations, wipeGuardAnnotation)
	} else if pendingWipe(&live) {
		// Transfer only after old Jobs and live pods have drained; next pass
		// fences the workload for this new token before launching a worker.
		live.Annotations[wipeGuardAnnotation] = live.Annotations[WipeRequestedAnnotation]
		live.Annotations[lifecycleOperationAnnotation] = lifecycleOperationJSON(lifecycleOperation{lifecycleIdentity: wipeLifecycleIdentity(&live, live.Annotations[WipeRequestedAnnotation])})
		live.Spec.Suspend = true
	} else {
		delete(live.Annotations, wipeGuardAnnotation)
	}
	if live.Annotations[wipeSuccessAnnotation] == token {
		delete(live.Annotations, wipeSuccessAnnotation)
	}
	if err := r.Update(ctx, &live); err != nil {
		return err
	}
	*gs = live
	return nil
}

// Persist success before deleting its Job, so restart during foreground drain
// cannot lose success proof and recreate a destructive writer for this token.
func (r *GameServerReconciler) recordWipeSuccess(ctx context.Context, gs *gameplanev1alpha1.GameServer, token string) error {
	var live gameplanev1alpha1.GameServer
	if err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
		return client.IgnoreNotFound(err)
	}
	if live.UID != gs.UID || live.Annotations[wipeGuardAnnotation] != token || live.Annotations[WipeRequestedAnnotation] != token || !pendingWipe(&live) || live.Annotations[restoreGuardAnnotation] != "" {
		return nil
	}
	live.Annotations[wipeSuccessAnnotation] = token
	if err := r.Update(ctx, &live); err != nil {
		return err
	}
	*gs = live
	return nil
}
