package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	effectiveTemplateAnnotation     = "gameplane.local/effective-template-revision"
	templateRevisionAnnotation      = "gameplane.local/template-revision"
	templateSnapshotLabel           = "gameplane.local/template-snapshot"
	templateSnapshotKey             = "template.json"
	snapshotModuleVersionKey        = "module-version"
	baselineTemplateAnnotation      = "gameplane.local/template-baseline"
	baselineWorkloadAnnotation      = "gameplane.local/template-baseline-workload"
	baselineInputsAnnotation        = "gameplane.local/template-baseline-inputs"
	cancelTemplateRolloutAnnotation = "gameplane.local/cancel-template-rollout"
)

// Hash and persist content, not resourceVersion: status/metadata-only updates
// must not restart games. Name and the complete spec are all rendering inputs.
func templateSnapshot(tmpl *gameplanev1alpha1.GameTemplate) ([]byte, string, error) {
	content := gameplanev1alpha1.GameTemplate{ObjectMeta: metav1.ObjectMeta{Name: tmpl.Name}, Spec: *tmpl.Spec.DeepCopy()}
	data, err := json.Marshal(content)
	if err != nil {
		return nil, "", err
	}
	if len(data) > 900*1024 {
		return nil, "", fmt.Errorf("template snapshot exceeds 900 KiB")
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

func validTemplateRevision(revision string) bool {
	decoded, err := hex.DecodeString(revision)
	return err == nil && len(decoded) == sha256.Size && hex.EncodeToString(decoded) == revision
}

func templateSnapshotName(gs *gameplanev1alpha1.GameServer, revision string) string {
	identity := sha256.Sum256([]byte(string(gs.UID) + "/" + gs.Namespace + "/" + gs.Name))
	return fmt.Sprintf("gpt-%x-%s", identity[:8], revision[:32])
}

func loadTemplateSnapshot(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer, revision string) (*gameplanev1alpha1.GameTemplate, error) {
	if !validTemplateRevision(revision) {
		return nil, fmt.Errorf("invalid effective template revision")
	}
	var cm corev1.ConfigMap
	if err := reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: templateSnapshotName(gs, revision)}, &cm); err != nil {
		return nil, fmt.Errorf("read pinned template snapshot: %w", err)
	}
	if !immutableRecord(&cm, gs, "GameServer") || cm.Name != templateSnapshotName(gs, revision) {
		return nil, fmt.Errorf("template snapshot is foreign, mutable or deleting")
	}
	var tmpl gameplanev1alpha1.GameTemplate
	if err := json.Unmarshal([]byte(cm.Data[templateSnapshotKey]), &tmpl); err != nil {
		return nil, fmt.Errorf("decode template snapshot: %w", err)
	}
	_, digest, err := templateSnapshot(&tmpl)
	if err != nil {
		return nil, err
	}
	if digest != revision || tmpl.Name != gs.Spec.TemplateRef.Name {
		return nil, fmt.Errorf("template snapshot content does not match pinned revision")
	}
	readSnapshotOrigin(&tmpl, cm.Data)
	return &tmpl, nil
}

// Existing pre-upgrade operations may not have a pin yet. Once a pin exists,
// absence/corruption must fail closed rather than silently reading latest.
func effectiveGameTemplate(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer) (*gameplanev1alpha1.GameTemplate, error) {
	if revision, pinned := gs.Annotations[effectiveTemplateAnnotation]; pinned {
		return loadTemplateSnapshot(ctx, reader, gs, revision)
	}
	var tmpl gameplanev1alpha1.GameTemplate
	if err := reader.Get(ctx, client.ObjectKey{Name: gs.Spec.TemplateRef.Name}, &tmpl); err != nil {
		return nil, err
	}
	if tmpl.Name != gs.Spec.TemplateRef.Name || tmpl.Namespace != "" || tmpl.DeletionTimestamp != nil {
		return nil, fmt.Errorf("catalog template is foreign or deleting")
	}
	return &tmpl, nil
}

// volumeWorkerTemplate supports a legacy primary claim whose unpinned
// catalog entry disappeared. An empty template preserves server overrides
// without inventing provenance. Pinned snapshots must always be readable.
func volumeWorkerTemplate(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer) (*gameplanev1alpha1.GameTemplate, bool, error) {
	tmpl, err := effectiveGameTemplate(ctx, reader, gs)
	if err == nil {
		return tmpl, true, nil
	}
	if _, pinned := gs.Annotations[effectiveTemplateAnnotation]; pinned || !apierrors.IsNotFound(err) {
		return nil, false, fmt.Errorf("resolve volume worker template: %w", err)
	}
	return &gameplanev1alpha1.GameTemplate{}, false, nil
}

func (r *GameServerReconciler) saveTemplateSnapshot(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) (string, error) {
	data, revision, err := templateSnapshot(tmpl)
	if err != nil {
		return "", err
	}
	immutable := true
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: templateSnapshotName(gs, revision), Namespace: gs.Namespace, Labels: map[string]string{templateSnapshotLabel: string(gs.UID)}}, Immutable: &immutable, Data: map[string]string{templateSnapshotKey: string(data)}}
	// Origin is independent of the workload revision. Recording verification
	// metadata must never roll a running game. The snapshot's data is immutable.
	if err := writeSnapshotOrigin(tmpl, cm.Data); err != nil {
		return "", err
	}
	if err := controllerutil.SetControllerReference(gs, cm, r.Scheme); err != nil {
		return "", err
	}
	if err := r.Create(ctx, cm); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", err
	}
	_, err = loadTemplateSnapshot(ctx, r.wipeReader(), gs, revision)
	return revision, err
}

// Snapshot origins and quick-action history require the same sole controller.
func templateModuleController(tmpl *gameplanev1alpha1.GameTemplate) *metav1.OwnerReference {
	owner := metav1.GetControllerOf(tmpl)
	if owner != nil && len(tmpl.OwnerReferences) == 1 && owner.Kind == "Module" &&
		owner.APIVersion == gameplanev1alpha1.GroupVersion.String() && owner.Name != "" && owner.UID != "" {
		return owner
	}
	return nil
}

func writeSnapshotOrigin(tmpl *gameplanev1alpha1.GameTemplate, data map[string]string) error {
	data["access-template-uid"] = string(tmpl.UID)
	proof, declared := tmpl.Annotations[provenance.ProofAnnotation]
	if owner := templateModuleController(tmpl); owner != nil {
		data["access-module-uid"] = string(owner.UID)
		data["access-module-name"] = owner.Name
	}
	if version := tmpl.Labels[gameplanev1alpha1.LabelModuleVersion]; version != "" {
		data[snapshotModuleVersionKey] = version
	}
	if declared {
		if proof == "" || proof == provenance.PendingProof || tmpl.UID == "" || data["access-module-uid"] == "" {
			return fmt.Errorf("waiting for verified module origin for template %q", tmpl.Name)
		}
		data["access-proof"] = proof
	}
	return nil
}

func readSnapshotOrigin(tmpl *gameplanev1alpha1.GameTemplate, data map[string]string) {
	tmpl.UID = types.UID(data["access-template-uid"])
	tmpl.OwnerReferences = nil
	tmpl.Annotations = nil
	tmpl.Labels = nil
	if version := data[snapshotModuleVersionKey]; version != "" {
		tmpl.Labels = map[string]string{gameplanev1alpha1.LabelModuleVersion: version}
	}
	if uid := data["access-module-uid"]; uid != "" {
		name := data["access-module-name"]
		if name == "" {
			name = tmpl.Name
		}
		tmpl.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(&metav1.ObjectMeta{Name: name, UID: types.UID(uid)}, gameplanev1alpha1.GroupVersion.WithKind("Module"))}
	}
	// Pre-upgrade unsigned module snapshots can carry an empty data key.
	// Keep any non-empty claim even when the owner is missing so it cannot
	// be reissued as an unsigned template by a restore or rollout.
	if proof := data["access-proof"]; proof != "" {
		tmpl.Annotations = map[string]string{provenance.ProofAnnotation: proof}
	}
}

// reconcileTemplateRevision runs before every template-dependent calculation.
// A true second result asks the caller to re-read admission state next pass.
func (r *GameServerReconciler) reconcileTemplateRevision(ctx context.Context, gs *gameplanev1alpha1.GameServer) (*gameplanev1alpha1.GameTemplate, bool, error) {
	// Cancellation must work even when the admitted snapshot or catalog is
	// missing. A Rollout has no copy worker of its own; recover predecessor
	// workers/quiesce first, then fence stale workload writes on release.
	if op, held, err := lifecycleOwner(gs); err != nil {
		return nil, false, err
	} else if held && op.Kind == "Rollout" && gs.Annotations[cancelTemplateRolloutAnnotation] == op.Token {
		ready, err := recoverLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, op, r.OperationQuiescer)
		if err != nil || !ready {
			return nil, true, err
		}
		if err := clearLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, op.lifecycleIdentity); err != nil {
			return nil, true, err
		}
		// Preserve both effective pin and power intent, whether shutdown has
		// started or the server is still running. Prevent automatic readmission.
		gs.Spec.TemplateRollout = &gameplanev1alpha1.TemplateRolloutSpec{Policy: "OnRequest"}
		return nil, true, r.Update(ctx, gs)
	}
	var installed gameplanev1alpha1.GameTemplate
	err := r.wipeReader().Get(ctx, client.ObjectKey{Name: gs.Spec.TemplateRef.Name}, &installed)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, false, err
	}
	desired := ""
	if err == nil {
		if gs.Annotations[effectiveTemplateAnnotation] == "" {
			if approved := gs.Annotations["gameplane.local/provisioned-template-uid"]; approved != "" && string(installed.UID) != approved {
				return nil, false, fmt.Errorf("approved GameTemplate was replaced before provisioning")
			}
		}
		_, desired, err = templateSnapshot(&installed)
		if err != nil {
			return nil, false, err
		}
	}
	pin := gs.Annotations[effectiveTemplateAnnotation]
	if pin != "" && pin == desired {
		if err := r.adoptSnapshotOrigin(ctx, gs, &installed, pin); err != nil {
			return nil, false, err
		}
	}
	var effective *gameplanev1alpha1.GameTemplate
	if pin != "" {
		effective, err = loadTemplateSnapshot(ctx, r.wipeReader(), gs, pin)
		if err != nil {
			return nil, false, err
		}
	} else if desired != "" {
		effective = &installed
	}
	op, held, err := lifecycleOwner(gs)
	if err != nil {
		return nil, false, err
	}
	if pin == "" && held && op.Kind == "Rollout" {
		effective, err = loadTemplateSnapshot(ctx, r.wipeReader(), gs, op.Token)
		if err != nil {
			return nil, false, err
		}
	}
	if effective == nil {
		return nil, false, fmt.Errorf("GameTemplate %q not found", gs.Spec.TemplateRef.Name)
	}
	if pin != "" {
		changed, err := r.recordAccessTransition(ctx, gs, effective, effective)
		if err != nil {
			return nil, false, err
		}
		if changed {
			return effective, true, r.Update(ctx, gs)
		}
	}
	if err := r.reportTemplateRevision(ctx, gs, desired, op, held); err != nil {
		return nil, false, err
	}
	if pin == "" && desired != "" && gs.Annotations[cancelTemplateRolloutAnnotation] == desired {
		// An aborted first pin must not render the canceled catalog content
		// without admission. Existing resources remain available for cleanup.
		return effective, true, nil
	}
	if pin == "" && gs.Annotations[restoreTemplateAnnotation] != "" {
		// The Restore must copy its durable source snapshot before even a
		// stopped StatefulSet is rendered, otherwise InitialStartup could
		// preserve a workload derived from the newest catalog template.
		return effective, true, nil
	}
	if held && op.Kind == "Rollout" {
		ready, err := recoverLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, op, r.OperationQuiescer)
		if err != nil || !ready {
			return effective, true, err
		}
		target := effective
		if !op.Baseline && op.Token != pin {
			// The admitted target survives a subsequent catalog update.
			target, err = loadTemplateSnapshot(ctx, r.wipeReader(), gs, op.Token)
			if err != nil {
				return nil, false, err
			}
		}
		if err := r.validateHostportArchitecture(ctx, gs, target); err != nil {
			return effective, false, err
		}
		// Refuse a target that would bind a reserved node port before the
		// rollout drains the running server.
		if err := validateHostportPorts(gs, target); err != nil {
			return effective, false, err
		}
		if err := validateSidecarPorts(target); err != nil {
			return effective, false, err
		}
		if op.Baseline {
			if r.baselineNeedsDrain(op) {
				drained, err := r.templateWorkloadDrained(ctx, gs)
				if !drained || err != nil {
					// Continue to desiredReplicas with the durable owner held. The
					// StatefulSet may scale down but must keep its Pod template.
					return effective, false, err
				}
			}
			return effective, true, r.initializeTemplateBaseline(ctx, gs, op)
		}
		if op.Token != pin {
			if err := validateTemplateTransition(gs, effective, target); err != nil {
				return nil, false, err
			}
			if _, err := materializeConfig(gs, target); err != nil {
				return nil, false, err
			}
			if _, err := resolveVersion(gs, target); err != nil {
				return nil, false, err
			}
			if err := r.GameWorkloadPolicy.validate(gs, target); err != nil {
				return effective, false, workloadPolicyRejection{err}
			}
			if err := r.validateWorkloadIdentity(resolveGameSecurity(target, gs)); err != nil {
				return nil, false, err
			}
			drained, err := r.templateWorkloadDrained(ctx, gs)
			if err != nil || !drained {
				return effective, false, err
			}
			if err := pruneEmptyProtectedConfigKeys(gs); err != nil {
				return nil, false, err
			}
			// The pool ports were reserved at admission; this confirms they
			// still are before the switch publishes them.
			if reserved, err := r.reservePoolPortsForRollout(ctx, gs, target); err != nil || !reserved {
				return effective, false, err
			}
			if _, err := r.recordAccessTransition(ctx, gs, effective, target); err != nil {
				return effective, false, err
			}
			gs.Annotations[effectiveTemplateAnnotation] = op.Token
			delete(gs.Annotations, stopRequestedAtAnnotation)
			return effective, true, r.Update(ctx, gs)
		}
		observed, err := r.templateWorkloadAdopted(ctx, gs, pin)
		if err != nil || !observed {
			return effective, false, err
		}
		// Clean obsolete content before releasing, including when Automatic
		// already has another catalog revision queued for the next pass.
		if err := r.pruneTemplateSnapshots(ctx, gs); err != nil {
			return nil, false, err
		}
		if err := clearLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, op.lifecycleIdentity); err != nil {
			return nil, false, err
		}
		return effective, true, r.Update(ctx, gs)
	}
	// Existing owners continue rendering the old pin; initial startup of a
	// restore may proceed even before the first post-upgrade pin is recorded.
	if held {
		return effective, false, nil
	}
	// An earlier operator may have recorded a first pin while preserving the
	// original, unversioned Pod. Migrate that baseline under the same fence
	// when the worker policy is enabled later, even with OnRequest updates.
	migrateBaseline := (r.GameWorkloadPolicy != nil || effective.Spec.RequiredNodeArchitecture != "") &&
		pin != "" && gs.Annotations[baselineTemplateAnnotation] == pin
	if (desired != "" && desired != pin) || migrateBaseline {
		target, revision := &installed, desired
		if migrateBaseline {
			target, revision = effective, pin
		}
		policy := gs.Spec.TemplateRollout
		admit := pin == "" || migrateBaseline || policy == nil || policy.Policy == "" || policy.Policy == "Automatic" || policy.RequestedRevision == revision
		if gs.Annotations[cancelTemplateRolloutAnnotation] == revision {
			admit = false
		}
		if admit {
			if err := r.validateHostportArchitecture(ctx, gs, target); err != nil {
				return effective, false, err
			}
			// Refuse a target that would bind a reserved node port or publish
			// a sidecar port before it is claimed, so the rejection never holds
			// the lifecycle owner.
			if err := validateHostportPorts(gs, target); err != nil {
				return effective, false, err
			}
			if err := validateSidecarPorts(target); err != nil {
				return effective, false, err
			}
			if err := validateTemplateTransition(gs, effective, target); err != nil {
				return nil, false, err
			}
			if _, err := materializeConfig(gs, target); err != nil {
				return nil, false, err
			}
			if _, err := resolveVersion(gs, target); err != nil {
				return nil, false, err
			}
			if err := r.GameWorkloadPolicy.validate(gs, target); err != nil {
				return effective, false, workloadPolicyRejection{err}
			}
			if err := r.validateWorkloadIdentity(resolveGameSecurity(target, gs)); err != nil {
				return nil, false, err
			}
			// Do not replace an unrelated restart or already-issued stop.
			pending, err := backupLifecycleTransitionPending(ctx, r.wipeReader(), gs)
			if err != nil || pending {
				return effective, false, err
			}
			// Reserve the target's pool ports before the rollout drains the
			// running server; without them it keeps its current revision.
			if reserved, err := r.reservePoolPortsForRollout(ctx, gs, target); err != nil || !reserved {
				return effective, false, err
			}
			revision, err := r.saveTemplateSnapshot(ctx, gs, target)
			if err != nil {
				return nil, false, err
			}
			want := lifecycleIdentity{Kind: "Rollout", Name: gs.Name, UID: gs.UID, TargetUID: gs.UID, Generation: gs.Generation, Token: revision, Baseline: pin == "" || migrateBaseline}
			want.ArchitectureDrain = want.Baseline && target.Spec.RequiredNodeArchitecture != ""
			claimed, err := claimLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, want, r.OperationQuiescer)
			return effective, claimed, err
		}
	}
	if err := r.validateHostportArchitecture(ctx, gs, effective); err != nil {
		return effective, false, err
	}
	return effective, false, r.pruneTemplateSnapshots(ctx, gs)
}

func (r *GameServerReconciler) baselineNeedsDrain(op lifecycleOperation) bool {
	return op.Baseline && (r.GameWorkloadPolicy != nil || op.ArchitectureDrain)
}

// baselineStopTemplate uses only an owned running Pod and its verified snapshot.
// An unversioned game retains its Kubernetes termination grace and receives no catalog commands.
func (r *GameServerReconciler) baselineStopTemplate(ctx context.Context, gs *gameplanev1alpha1.GameServer) (*gameplanev1alpha1.GameTemplate, error) {
	revision, err := observedTemplateRevision(ctx, r.wipeReader(), gs)
	if err != nil {
		return nil, err
	}
	if revision != "" {
		tmpl, err := loadTemplateSnapshot(ctx, r.wipeReader(), gs, revision)
		if !apierrors.IsNotFound(err) {
			return tmpl, err
		}
	}
	return &gameplanev1alpha1.GameTemplate{}, nil
}

// Baseline captures render inputs rather than comparing reconstructed PodSpecs:
// API defaults/admission fields must not turn feature installation into a fleet
// rollout. These fields deliberately exclude power intent, service-only config,
// capture opt-in, scheduling backups and the rollout policy itself.
func (r *GameServerReconciler) baselineRenderInputs(gs *gameplanev1alpha1.GameServer, revision string, tmpl *gameplanev1alpha1.GameTemplate) (string, error) {
	spec := gs.Spec.DeepCopy()
	spec.Suspend = false
	// Security overrides are applied only at a start from zero replicas (see
	// reconcileStatefulSet), so saving one must not change the baseline hash
	// and rewrite a running pod (spec 030, FR-008, T075).
	// The termination grace period is applied the same way.
	spec.TerminationGracePeriodSeconds = nil
	spec.StopGracePeriodSeconds, spec.TemplateRollout, spec.BackupPolicy, spec.Idle, spec.Capture, spec.Security = nil, nil, nil, nil, nil, nil
	if spec.Networking.Expose == "Hostport" {
		spec.Networking = gameplanev1alpha1.GameServerNetworking{Expose: "Hostport"}
	} else {
		spec.Networking = gameplanev1alpha1.GameServerNetworking{}
	}
	data, err := json.Marshal(struct {
		Spec                                                 *gameplanev1alpha1.GameServerSpec
		Revision, AgentImage, AgentLogLevel, ConfigInitImage string
		AgentImagePullPolicy                                 string
		RestrictedWorkloads                                  bool
		AgentTokenExpirationSeconds                          int64
		AgentResources                                       *corev1.ResourceRequirements
	}{spec, revision, r.AgentImage, r.AgentLogLevel, r.ConfigInitImage, r.agentPullPolicy(tmpl), r.RestrictedWorkloads, r.AgentTokenExpirationSeconds, r.AgentResources})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (r *GameServerReconciler) initializeTemplateBaseline(ctx context.Context, gs *gameplanev1alpha1.GameServer, op lifecycleOperation) error {
	target, err := loadTemplateSnapshot(ctx, r.wipeReader(), gs, op.Token)
	if err != nil {
		return err
	}
	if err := validateTemplateTransition(gs, nil, target); err != nil {
		return err
	}
	if err := r.GameWorkloadPolicy.validate(gs, target); err != nil {
		return workloadPolicyRejection{err}
	}
	var ss appsv1.StatefulSet
	err = r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &ss)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err == nil {
		if !currentServerWorkload(&ss, gs) {
			return fmt.Errorf("baseline workload belongs to another server")
		}
		// A real spec edit after admission must render normally. Recording
		// its new inputs against the old workload would silently swallow it.
		if !r.baselineNeedsDrain(op) && gs.Generation == op.Generation {
			inputs, err := r.baselineRenderInputs(gs, op.Token, target)
			if err != nil {
				return err
			}
			gs.Annotations[baselineTemplateAnnotation] = op.Token
			gs.Annotations[baselineWorkloadAnnotation] = string(ss.UID)
			gs.Annotations[baselineInputsAnnotation] = inputs
		}
	}
	if r.baselineNeedsDrain(op) {
		delete(gs.Annotations, baselineTemplateAnnotation)
		delete(gs.Annotations, baselineWorkloadAnnotation)
		delete(gs.Annotations, baselineInputsAnnotation)
		delete(gs.Annotations, stopRequestedAtAnnotation)
	}
	if err := pruneEmptyProtectedConfigKeys(gs); err != nil {
		return err
	}
	if _, err := r.recordAccessTransition(ctx, gs, nil, target); err != nil {
		return err
	}
	gs.Annotations[effectiveTemplateAnnotation] = op.Token
	if err := clearLifecycleOperation(ctx, r.Client, r.wipeReader(), gs, op.lifecycleIdentity); err != nil {
		return err
	}
	return r.Update(ctx, gs)
}

func validateTemplateTransition(gs *gameplanev1alpha1.GameServer, previous, target *gameplanev1alpha1.GameTemplate) error {
	if err := validateProbeHosts(effectiveGameProbes(gs, target)); err != nil {
		return err
	}
	return validateTemplatePasswordTransition(gs, previous, target)
}

func (r *GameServerReconciler) preserveBaselinePodTemplate(ctx context.Context, gs *gameplanev1alpha1.GameServer, ss *appsv1.StatefulSet, tmpl *gameplanev1alpha1.GameTemplate) (bool, error) {
	pin := gs.Annotations[effectiveTemplateAnnotation]
	if pin == "" || gs.Annotations[baselineTemplateAnnotation] != pin || string(ss.UID) != gs.Annotations[baselineWorkloadAnnotation] || ss.Spec.Template.Annotations[templateRevisionAnnotation] != "" {
		return false, nil
	}
	if r.GameWorkloadPolicy != nil {
		// The migration clears these baseline markers only after draining.
		return true, nil
	}
	inputs, err := r.baselineRenderInputs(gs, pin, tmpl)
	if err != nil || inputs != gs.Annotations[baselineInputsAnnotation] {
		return false, err
	}
	// Provenance initialization must not suppress a real security upgrade.
	// This also covers installing credential isolation and revisions together.
	if ss.Spec.Template.Spec.AutomountServiceAccountToken == nil || *ss.Spec.Template.Spec.AutomountServiceAccountToken || r.RestrictedWorkloads != (ss.Spec.Template.Annotations[workloadSecurityLabel] != "") {
		return false, nil
	}
	for _, c := range ss.Spec.Template.Spec.Containers {
		if c.Name == gameContainerName && probeHostField(gameplanev1alpha1.GameProbesSpec{
			Readiness: c.ReadinessProbe, Liveness: c.LivenessProbe, Startup: c.StartupProbe,
		}) != "" {
			// The desired probes passed validation. Render them in place of
			// the unsafe pre-upgrade pod template.
			return false, nil
		}
	}
	projected := false
	for _, volume := range ss.Spec.Template.Spec.Volumes {
		if volume.Name == agentTokenVolumeName && volume.Projected != nil {
			projected = true
		}
	}
	if !projected {
		return false, nil
	}
	// Stamp while already drained, before resume; never stamp an existing
	// unannotated Pod or use its name as evidence of a known running revision.
	if ss.Spec.Replicas != nil && *ss.Spec.Replicas == 0 && ss.Status.Replicas == 0 && ss.Status.ObservedGeneration >= ss.Generation {
		var pod corev1.Pod
		err := r.wipeReader().Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func (r *GameServerReconciler) reportTemplateRevision(ctx context.Context, gs *gameplanev1alpha1.GameServer, desired string, op lifecycleOperation, held bool) error {
	running, err := observedTemplateRevision(ctx, r.wipeReader(), gs)
	if err != nil {
		return err
	}
	base := gs.DeepCopy()
	gs.Status.TemplateRevision = &gameplanev1alpha1.TemplateRevisionStatus{Desired: desired, Effective: gs.Annotations[effectiveTemplateAnnotation], Running: running}
	switch {
	case held && op.Kind == "Rollout":
		setTemplateCondition(gs, metav1.ConditionTrue, "AdoptingRevision", "The admitted template revision is being adopted.")
	case gs.Annotations[cancelTemplateRolloutAnnotation] == desired && desired != "":
		setTemplateCondition(gs, metav1.ConditionTrue, "RolloutCanceled", "Template adoption was canceled; the effective pin and power intent are retained. Remove the cancellation annotation before requesting this revision again.")
	case desired == "":
		setTemplateCondition(gs, metav1.ConditionUnknown, "TemplateUnavailable", "The installed template is unavailable; the effective snapshot is retained.")
	case desired == gs.Annotations[effectiveTemplateAnnotation]:
		setTemplateCondition(gs, metav1.ConditionFalse, "RevisionCurrent", "The installed template revision is effective.")
	case held:
		setTemplateCondition(gs, metav1.ConditionTrue, "OperationInProgress", "Template adoption waits for the active lifecycle operation to finish.")
	default:
		setTemplateCondition(gs, metav1.ConditionTrue, "RevisionAvailable", "An installed template revision is waiting for admission.")
	}
	if reflect.DeepEqual(base.Status, gs.Status) {
		return nil
	}
	return r.Status().Patch(ctx, gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
}

func setTemplateCondition(gs *gameplanev1alpha1.GameServer, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&gs.Status.Conditions, metav1.Condition{Type: "TemplateUpdatePending", Status: status, Reason: reason, Message: message, ObservedGeneration: gs.Generation})
}

func ownedTemplatePod(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer) (*corev1.Pod, error) {
	var ss appsv1.StatefulSet
	if err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !currentServerWorkload(&ss, gs) {
		return nil, nil
	}
	var pod corev1.Pod
	if err := reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !soleWorkloadController(&pod, &ss, "StatefulSet") || !pod.DeletionTimestamp.IsZero() {
		return nil, nil
	}
	return &pod, nil
}

func observedTemplateRevision(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer) (string, error) {
	pod, err := ownedTemplatePod(ctx, reader, gs)
	if err != nil || pod == nil {
		return "", err
	}
	revision := pod.Annotations[templateRevisionAnnotation]
	if !validTemplateRevision(revision) {
		return "", nil
	}
	for _, container := range pod.Status.ContainerStatuses {
		if container.Name == "game" && container.State.Running != nil {
			return revision, nil
		}
	}
	return "", nil
}

func (r *GameServerReconciler) templateWorkloadDrained(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	var ss appsv1.StatefulSet
	if err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		if apierrors.IsNotFound(err) {
			op, held, err := lifecycleOwner(gs)
			if err != nil {
				return false, err
			}
			if held && op.Kind == "Rollout" && r.baselineNeedsDrain(op) {
				// A new server has no workload to fence. A deleted StatefulSet
				// can leave a terminating Pod that still holds the world.
				return r.templateWritersGone(ctx, gs, nil)
			}
		}
		return false, client.IgnoreNotFound(err)
	}
	if !currentServerWorkload(&ss, gs) {
		return false, fmt.Errorf("template rollout workload belongs to another server")
	}
	if ss.Annotations[lifecycleOperationAnnotation] != gs.Annotations[lifecycleOperationAnnotation] || ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 || ss.Status.Replicas != 0 || ss.Status.ObservedGeneration < ss.Generation {
		return false, nil
	}
	return r.templateWritersGone(ctx, gs, &ss)
}

// templateWritersGone also sees terminating or orphaned Pods that can still hold the world volume.
func (r *GameServerReconciler) templateWritersGone(ctx context.Context, gs *gameplanev1alpha1.GameServer, ss *appsv1.StatefulSet) (bool, error) {
	var pods corev1.PodList
	if err := r.wipeReader().List(ctx, &pods, client.InNamespace(gs.Namespace)); err != nil {
		return false, err
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Name == gs.Name+"-0" || (ss != nil && metav1.IsControlledBy(pod, ss)) || (liveRestorePod(pod) && podMountsRestoreTarget(pod, gs.Name)) {
			return false, nil
		}
	}
	return true, nil
}

func (r *GameServerReconciler) templateWorkloadAdopted(ctx context.Context, gs *gameplanev1alpha1.GameServer, revision string) (bool, error) {
	var ss appsv1.StatefulSet
	if err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if !currentServerWorkload(&ss, gs) || ss.Spec.Template.Annotations[templateRevisionAnnotation] != revision || ss.Status.ObservedGeneration < ss.Generation {
		return false, nil
	}
	if ss.Spec.Replicas != nil && *ss.Spec.Replicas == 0 {
		return r.templateWorkloadDrained(ctx, gs)
	}
	pod, err := ownedTemplatePod(ctx, r.wipeReader(), gs)
	return pod != nil && pod.Annotations[templateRevisionAnnotation] == revision, err
}

func (r *GameServerReconciler) pruneTemplateSnapshots(ctx context.Context, gs *gameplanev1alpha1.GameServer) error {
	var snapshots corev1.ConfigMapList
	if err := r.wipeReader().List(ctx, &snapshots, client.InNamespace(gs.Namespace), client.MatchingLabels{templateSnapshotLabel: string(gs.UID)}); err != nil {
		return err
	}
	pin := gs.Annotations[effectiveTemplateAnnotation]
	for i := range snapshots.Items {
		cm := &snapshots.Items[i]
		if !immutableRecord(cm, gs, "GameServer") || (validTemplateRevision(pin) && cm.Name == templateSnapshotName(gs, pin)) {
			continue
		}
		if err := r.Delete(ctx, cm, client.Preconditions{UID: &cm.UID, ResourceVersion: &cm.ResourceVersion}); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}
