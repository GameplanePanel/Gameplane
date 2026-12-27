package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// GameWorkloadPolicy is configured by the cluster administrator. The pool
// label and NoSchedule taint use the same key/value pair.
type GameWorkloadPolicy struct {
	PoolLabel        string            `json:"poolLabel"`
	PoolValue        string            `json:"poolValue"`
	RecoveryPools    []string          `json:"recoveryPools,omitempty"`
	MinCPURequest    resource.Quantity `json:"minCPURequest"`
	MaxCPURequest    resource.Quantity `json:"maxCPURequest"`
	MinMemoryRequest resource.Quantity `json:"minMemoryRequest"`
	MaxMemoryLimit   resource.Quantity `json:"maxMemoryLimit"`
}

// A workload policy rejection is a permanent configuration error. Callers
// can safely stop the effective workload or release a failed worker's guard.
type workloadPolicyRejection struct{ error }

// A placement rejection with valid game resources permits a wipe to
// recover data on an already-bound volume independently of game scheduling.
type gamePlacementRejection struct{ error }

// reconcileRejectedGameWorkload permits a suspended, owned server to drain while its requested configuration is invalid.
func (r *GameServerReconciler) reconcileRejectedGameWorkload(ctx context.Context, gs *gameplanev1alpha1.GameServer,
	effective *gameplanev1alpha1.GameTemplate, rejection error,
) (ctrl.Result, error) {
	var result ctrl.Result
	var wipeState wipeWorkerState
	if gs.Annotations[wipeGuardAnnotation] != "" {
		// Validation normally returns before the wipe controller gets a turn.
		// Continue under the existing owner, including maintenance on a bound volume.
		version := gs.ResourceVersion
		if err := r.advanceWipe(ctx, gs, effective, &wipeState, rejection); err != nil {
			return requeueOnConflict(result, err)
		}
		if gs.ResourceVersion != version {
			return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
		}
	}
	if gs.Spec.Suspend {
		key := client.ObjectKeyFromObject(gs)
		var live gameplanev1alpha1.GameServer
		if err := r.wipeReader().Get(ctx, key, &live); err != nil {
			return result, client.IgnoreNotFound(err)
		}
		if !live.Spec.Suspend || live.UID != gs.UID || live.Generation != gs.Generation ||
			live.ResourceVersion != gs.ResourceVersion || live.DeletionTimestamp != nil ||
			live.Annotations[effectiveTemplateAnnotation] != gs.Annotations[effectiveTemplateAnnotation] {
			return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
		}
		if live.Spec.Networking.Expose == "Hostport" {
			// Explicit endpoint migration must be able to release a sleeping
			// server's host ports even while its template is inadmissible.
			waker := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: live.Namespace, Name: live.Name + "-waker"}}
			if err := r.deleteIfControlledBy(ctx, &live, waker, client.PropagationPolicy(metav1.DeletePropagationForeground)); err != nil {
				return requeueOnConflict(result, err)
			}
		}
		var ss appsv1.StatefulSet
		err := r.wipeReader().Get(ctx, key, &ss)
		if err != nil && !apierrors.IsNotFound(err) {
			return result, err
		}
		if err == nil && currentServerWorkload(&ss, &live) && (ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0) {
			if live.Annotations[effectiveTemplateAnnotation] == "" {
				// A legacy workload has no verified template pin. Use its own
				// Kubernetes termination grace instead of sending commands from
				// catalog content that may never have run on this server.
				effective = &gameplanev1alpha1.GameTemplate{}
			}
			op, held, err := lifecycleOwner(&live)
			if err != nil {
				return result, err
			}
			var replicas int32
			if held && op.Kind == "Rollout" && op.Baseline && len(op.Recovery) == 0 {
				// Baseline normally preserves the existing workload. An explicit
				// stop can still drain it while the new baseline is inadmissible.
				replicas, result.RequeueAfter, err = r.softStop(ctx, &live, effective)
			} else {
				replicas, result.RequeueAfter, err = r.desiredReplicas(ctx, &live, effective, idleAwake, &wipeState)
			}
			if err != nil {
				return requeueOnConflict(result, err)
			}
			// softStop can persist the stop timestamp. This pass began with
			// the same revision, so the checked response is safe for status.
			*gs = live
			if replicas == 0 {
				base := ss.DeepCopy()
				ss.Spec.Replicas = &replicas
				// Pin the original StatefulSet resourceVersion and preserve every
				// field of the existing Pod template, including its revision.
				if err := r.Patch(ctx, &ss, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
					return requeueOnConflict(result, err)
				}
			}
		}
	}
	// Orphan wipe Pods do not enqueue this server after their Job is gone.
	// Continue polling their drain even after the StatefulSet has scaled to zero.
	if gs.Annotations[wipeGuardAnnotation] != "" && (result.RequeueAfter == 0 || result.RequeueAfter > wipeDrainPoll) &&
		!r.settledWipeFailure(ctx, gs, &wipeState) {
		result.RequeueAfter = wipeDrainPoll
	}
	return requeueOnConflict(result, r.setPhase(ctx, gs, rejection.Error()))
}

// ParseGameWorkloadPolicy rejects incomplete or unrecognized configuration at startup.
func ParseGameWorkloadPolicy(raw string) (*GameWorkloadPolicy, error) {
	if raw == "" {
		return nil, nil
	}
	var policy GameWorkloadPolicy
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil {
		return nil, fmt.Errorf("decode game workload policy: %w", err)
	}
	if err := decoder.Decode(new(any)); err == nil {
		return nil, fmt.Errorf("expected a single game workload policy object")
	} else if err != io.EOF {
		return nil, fmt.Errorf("decode trailing game workload policy data: %w", err)
	}
	if !validWorkerPool(policy.PoolLabel, policy.PoolValue) {
		return nil, fmt.Errorf("poolLabel and poolValue must identify a valid, nonempty worker label")
	}
	for i, pool := range policy.RecoveryPools {
		key, value, _ := strings.Cut(pool, "=")
		if !validWorkerPool(key, value) {
			return nil, fmt.Errorf("recoveryPools[%d]: expected one worker label key=value, got %q", i, pool)
		}
	}
	if policy.MinCPURequest.Sign() <= 0 || policy.MaxCPURequest.Cmp(policy.MinCPURequest) < 0 ||
		policy.MinMemoryRequest.Sign() <= 0 || policy.MaxMemoryLimit.Cmp(policy.MinMemoryRequest) < 0 {
		return nil, fmt.Errorf("CPU and memory bounds require positive minimums and maximums at least as large")
	}
	return &policy, nil
}

// validate checks the merged game resources and placement before the controller can create or change a workload.
func (p *GameWorkloadPolicy) validate(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) error {
	resourceErr := p.validateResources(gs, tmpl)
	if placementErr := p.validatePlacement(gs, tmpl); placementErr != nil {
		if resourceErr != nil {
			// Report placement first, even when resource limits also block recovery.
			return placementErr
		}
		return gamePlacementRejection{placementErr}
	}
	return resourceErr
}

func (p *GameWorkloadPolicy) validateResources(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) error {
	res := effectiveResources(gs, tmpl)
	for name, request := range res.Requests {
		if limit, ok := res.Limits[name]; ok && request.Cmp(limit) > 0 {
			return fmt.Errorf("effective resources.requests.%s exceeds resources.limits.%s", name, name)
		}
	}
	if p == nil {
		return nil
	}
	// Quantity.String caches its result, so format copies: p is shared by all
	// GameServer workers.
	minCPU, maxCPU, minMemory, maxMemory := p.MinCPURequest, p.MaxCPURequest, p.MinMemoryRequest, p.MaxMemoryLimit
	cpu := res.Requests.Cpu()
	if cpu.Cmp(p.MinCPURequest) < 0 || cpu.Cmp(p.MaxCPURequest) > 0 {
		return fmt.Errorf("effective resources.requests.cpu must be between %s and %s", minCPU.String(), maxCPU.String())
	}
	request, limit := res.Requests.Memory(), res.Limits.Memory()
	if request.Cmp(p.MinMemoryRequest) < 0 || limit.IsZero() || limit.Cmp(p.MaxMemoryLimit) > 0 {
		return fmt.Errorf("effective resources.requests.memory must be at least %s, and resources.limits.memory must cover the request and stay within %s", minMemory.String(), maxMemory.String())
	}
	return nil
}

func (p *GameWorkloadPolicy) validatePlacement(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) error {
	if arch := tmpl.Spec.RequiredNodeArchitecture; arch != "" {
		if value, found := gs.Spec.NodeSelector[corev1.LabelArchStable]; found && value != arch {
			return fmt.Errorf("spec.nodeSelector sets %s=%q but the game template requires %q", corev1.LabelArchStable, value, arch)
		}
		if p != nil && p.PoolLabel == corev1.LabelArchStable && p.PoolValue != arch {
			return fmt.Errorf("game worker pool sets %s=%q but the game template requires %q", corev1.LabelArchStable, p.PoolValue, arch)
		}
	}
	if p == nil {
		return nil
	}
	if value, found := gs.Spec.NodeSelector[p.PoolLabel]; found && value != p.PoolValue {
		return fmt.Errorf("spec.nodeSelector conflicts with the required game worker pool %s=%s", p.PoolLabel, p.PoolValue)
	}
	for _, t := range gs.Spec.Tolerations {
		if t.Key != p.PoolLabel || t.Value != p.PoolValue || (t.Operator != corev1.TolerationOpEqual && t.Operator != "") ||
			t.Effect != corev1.TaintEffectNoSchedule || t.TolerationSeconds != nil {
			return fmt.Errorf("spec.tolerations may only tolerate %s=%s:NoSchedule", p.PoolLabel, p.PoolValue)
		}
	}
	return nil
}

// placement combines the template's executable architecture and the server's
// selectors with the administrator's dedicated worker-pool taint and label.
func (p *GameWorkloadPolicy) placement(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) (map[string]string, []corev1.Toleration) {
	selector := gs.Spec.NodeSelector
	if arch := tmpl.Spec.RequiredNodeArchitecture; arch != "" {
		selector = make(map[string]string, len(gs.Spec.NodeSelector)+1)
		maps.Copy(selector, gs.Spec.NodeSelector)
		selector[corev1.LabelArchStable] = arch
	}
	if p == nil {
		return selector, gs.Spec.Tolerations
	}
	return workerPlacement(p.PoolLabel, p.PoolValue, selector)
}

// readWorkerClaim permits first-consumer provisioning, but only once the
// PVC exists and belongs to the current server. Otherwise the scheduler
// could bind the Job to a claim created later by another workload.
func readWorkerClaim(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer, name string) (*corev1.PersistentVolumeClaim, error) {
	var claim corev1.PersistentVolumeClaim
	key := client.ObjectKey{Namespace: gs.Namespace, Name: name}
	if err := reader.Get(ctx, key, &claim); err != nil {
		return nil, fmt.Errorf("read game volume %s before scheduling worker: %w", key, err)
	}
	if claim.DeletionTimestamp != nil {
		return nil, fmt.Errorf("game volume %s is being deleted", key)
	}
	if claim.Name != name || claim.UID == "" || claim.Status.Phase == corev1.ClaimLost || !hasSoleController(&claim, gs, "GameServer") {
		return nil, workloadPolicyRejection{fmt.Errorf("%w: game volume %s is unavailable or has a different owner", errDataClaimNotOwned, key)}
	}
	return &claim, nil
}

// A first consumer can bind local storage, so it needs the game's placement.
// Once every claim is bound, PV topology governs placement. A recovery worker
// can then use its authorized tolerations. A backup retains its source's.
func (p *GameWorkloadPolicy) placeVolumeWorker(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer,
	tmpl *gameplanev1alpha1.GameTemplate, pod *corev1.PodSpec, boundTolerations []corev1.Toleration,
) error {
	// A stopped server can predate template snapshots and outlive its
	// catalog entry. It has no template architecture to merge, but its
	// selectors and the operator's worker pool still apply.
	if tmpl == nil {
		tmpl = &gameplanev1alpha1.GameTemplate{}
	}
	selector, tolerations := p.placement(gs, tmpl)
	affinity := hostportAffinity(gs)
	hasClaim, firstConsumer := false, false
	for _, volume := range pod.Volumes {
		if volume.PersistentVolumeClaim == nil {
			continue
		}
		pvc, err := readWorkerClaim(ctx, reader, gs, volume.PersistentVolumeClaim.ClaimName)
		if err != nil {
			return err
		}
		hasClaim = true
		firstConsumer = firstConsumer || pvc.Spec.VolumeName == ""
	}
	if !hasClaim || len(selector) == 0 && len(tolerations) == 0 && affinity == nil {
		return nil
	}
	if firstConsumer {
		if err := p.validatePlacement(gs, tmpl); err != nil {
			return workloadPolicyRejection{err}
		}
		pod.NodeSelector, pod.Tolerations, pod.Affinity = selector, tolerations, affinity
	} else if boundTolerations != nil {
		pod.Tolerations = boundTolerations
	}
	return nil
}

// boundRecoveryTolerations authorizes access to volumes in the current and
// historical game pools. Only operator configuration can grant that access.
func (p *GameWorkloadPolicy) boundRecoveryTolerations() []corev1.Toleration {
	if p == nil {
		return nil
	}
	tolerations := []corev1.Toleration{workerPoolToleration(p.PoolLabel, p.PoolValue)}
	for _, pool := range p.RecoveryPools {
		key, value, _ := strings.Cut(pool, "=") // validated by ParseGameWorkloadPolicy
		toleration := workerPoolToleration(key, value)
		if !slices.Contains(tolerations, toleration) {
			tolerations = append(tolerations, toleration)
		}
	}
	return tolerations
}

func validWorkerPool(key, value string) bool {
	return len(validation.IsQualifiedName(key)) == 0 && value != "" && len(validation.IsValidLabelValue(value)) == 0
}

func workerPlacement(key, value string, extra map[string]string) (map[string]string, []corev1.Toleration) {
	selector := make(map[string]string, len(extra)+1)
	maps.Copy(selector, extra)
	selector[key] = value
	return selector, []corev1.Toleration{workerPoolToleration(key, value)}
}

func workerPoolToleration(key, value string) corev1.Toleration {
	return corev1.Toleration{
		Key: key, Operator: corev1.TolerationOpEqual, Value: value, Effect: corev1.TaintEffectNoSchedule,
	}
}

// AuxiliaryWorkerPool selects the worker pool for Service wakers and relays.
type AuxiliaryWorkerPool struct{ key, value string }

// ParseAuxiliaryWorkerPool accepts one exact label and matching NoSchedule taint.
func ParseAuxiliaryWorkerPool(raw string) (*AuxiliaryWorkerPool, error) {
	if raw == "" {
		return nil, nil
	}
	key, value, ok := strings.Cut(raw, "=")
	if !ok || !validWorkerPool(key, value) {
		return nil, fmt.Errorf("expected one worker label key=value, got %q", raw)
	}
	return &AuxiliaryWorkerPool{key: key, value: value}, nil
}

func (r *GameServerReconciler) auxiliaryPlacement() (map[string]string, []corev1.Toleration) {
	if p := r.AuxiliaryWorkerPool; p != nil {
		return workerPlacement(p.key, p.value, nil)
	}
	if p := r.GameWorkloadPolicy; p != nil {
		return workerPlacement(p.PoolLabel, p.PoolValue, nil)
	}
	return nil, nil
}
