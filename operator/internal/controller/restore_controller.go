package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// RestoreReconciler drives a Restore through suspend → restic-restore Job
// → resume. The target GameServer is paused for the duration of the Job
// to serialize I/O against its data PVC.
type RestoreReconciler struct {
	client.Client
	// APIReader bypasses the informer cache for target/guard ownership,
	// workload and worker drainage, and reference-copy ownership checks.
	// Wired from mgr.GetAPIReader() in cmd/main.go, mirroring
	// GameServerReconciler.APIReader. May be nil
	// (e.g. in unit tests that construct a RestoreReconciler directly);
	// apiReader() falls back to Client in that case.
	APIReader client.Reader
	Scheme    *runtime.Scheme
	// ResticImage is the image for the restic restore Job. Set from an
	// operator flag so air-gapped installs can point it at a private
	// registry mirror. Empty falls back to DefaultResticImage.
	ResticImage string
	// BackupResources shares the backup worker resource configuration.
	BackupResources    *corev1.ResourceRequirements
	GameWorkloadPolicy *GameWorkloadPolicy
	// JobBackoffLimit / JobActiveDeadlineSeconds bound the restic restore Job.
	// Set from operator flags; nil / zero fall back to
	// DefaultBackupJobBackoffLimit / DefaultBackupJobActiveDeadlineSeconds.
	JobBackoffLimit          *int32
	JobActiveDeadlineSeconds int64
	// PreRestoreRecoveryPoint makes a restore take a restic snapshot of the
	// target's current data, and wait for it to succeed, before it writes to
	// the target's volumes: restic restores, and upload restores when the
	// server or its namespace has a usable repository
	// (restore_recovery_point.go). Set
	// from --backup-pre-restore-recovery-point (Helm
	// backups.preRestoreRecoveryPoint.enabled, default true); false keeps the
	// earlier flow.
	PreRestoreRecoveryPoint bool
	// OperationQuiescer completes an orphaned backup's cleanup before this
	// restore can acquire the same target. It never quiesces a restore.
	OperationQuiescer AgentQuiescer
	// UploadStagingStorageClass names the StorageClass of the staging volume an
	// upload restore is received and checked on. Empty uses the cluster default
	// class (spec 041, --backup-upload-staging-storage-class).
	UploadStagingStorageClass string
	// AgentImage runs upload workers and inspects the installed build for all-data restores.
	AgentImage string
	// AgentImagePullPolicy is the pull policy for AgentImage.
	AgentImagePullPolicy corev1.PullPolicy
	// AgentCASecretName and AgentCASecretNamespace locate the agent CA that
	// signs the receiver's TLS certificate.
	AgentCASecretName      string
	AgentCASecretNamespace string
	// InstallCertificates replaces that CA where it is set.
	InstallCertificates *InstallCertificates
	// RepositoryGate keeps two Jobs from preparing one repository at once. It
	// must be the instance the BackupReconciler uses; nil disables the wait.
	RepositoryGate *RepositoryGate
	// EventRecorder reports the safety copy of upload restores (spec 048) on
	// the Restore; nil (unit tests) records nothing.
	EventRecorder recorder.EventRecorder
	// SafetyCopyKeepDays is how many days a staging claim kept with the old
	// data after a failed roll-back stays; 0 keeps it until an admin deletes
	// it. Set from --backup-pre-restore-recovery-point-keep-days (spec 049's
	// keep window, OD-2 A of spec 048).
	SafetyCopyKeepDays int
}

// apiReader returns the uncached reader for live-consistency checks,
// falling back to the cached Client when APIReader is unset.
func (r *RestoreReconciler) apiReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// Writes to Restore status/finalizers, GameServers and StatefulSets are scoped
// to managed namespaces by role_namespace.yaml and the Helm chart's Role.
// These generated ClusterRole markers deliberately grant reads only.
// +kubebuilder:rbac:groups=gameplane.local,resources=restores,verbs=get;list;watch
// +kubebuilder:rbac:groups=gameplane.local,resources=gameservers,verbs=get;list;watch
// +kubebuilder:rbac:groups=gameplane.local,resources=backups,verbs=get;list;watch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch
// Upload restores read the PersistentVolume behind each target claim to copy its node affinity.
// +kubebuilder:rbac:groups=core,resources=persistentvolumes,verbs=get;list;watch

func (r *RestoreReconciler) Reconcile(ctx context.Context, req ctrl.Request) (_ ctrl.Result, reconcileErr error) {
	var rs gameplanev1alpha1.Restore
	if err := r.apiReader().Get(ctx, req.NamespacedName, &rs); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// Decided on the status as read, so only a persisted result lets a Job go.
	terminal := rs.Status.Phase == gameplanev1alpha1.RestorePhaseSucceeded || rs.Status.Phase == gameplanev1alpha1.RestorePhaseFailed
	recoveryRecorded := terminal || rs.Status.PreRestoreSnapshot != nil
	if rs.DeletionTimestamp.IsZero() && recoveryRecorded {
		defer func() {
			reconcileErr = errors.Join(reconcileErr, expireFinishedJob(ctx, r.Client, restoreRecoveryPointJobName(&rs), &rs))
			if terminal {
				reconcileErr = errors.Join(reconcileErr, expireFinishedJob(ctx, r.Client, "restore-"+rs.Name, &rs))
			}
		}()
	}
	if !rs.DeletionTimestamp.IsZero() && !terminal && rs.Spec.Upload != nil && safetyCopyInUse(&rs) {
		// A copy or roll-back worker may be changing the server's volumes:
		// it is driven to its end, so the volumes are whole or put back,
		// before the finalizer lets the workers go (spec 048).
		return r.uploadCopy(ctx, &rs)
	}
	if !rs.DeletionTimestamp.IsZero() || rs.Status.Phase == gameplanev1alpha1.RestorePhaseSucceeded ||
		rs.Status.Phase == gameplanev1alpha1.RestorePhaseFailed {
		if rs.Spec.Upload != nil {
			// Upload workers and the staging claim never outlive the Restore,
			// unless the claim holds the only copy of the old data (spec 048).
			if !rs.DeletionTimestamp.IsZero() {
				if err := r.keepClaimOnDelete(ctx, &rs); err != nil {
					return ctrl.Result{}, err
				}
			}
			if err := r.deleteUploadResources(ctx, &rs); err != nil {
				return ctrl.Result{}, err
			}
		}
		return r.cleanupRestore(ctx, &rs)
	}
	if rs.Spec.Upload != nil {
		return r.reconcileUpload(ctx, &rs)
	}

	// Pin the snapshotID at first observation so retention can't pull
	// the rug out from under us mid-restore.
	if rs.Status.SnapshotID == "" {
		var src gameplanev1alpha1.Backup
		if err := r.apiReader().Get(ctx, types.NamespacedName{Name: rs.Spec.BackupRef.Name, Namespace: rs.Namespace}, &src); err != nil {
			if apierrors.IsNotFound(err) {
				return r.fail(ctx, &rs, fmt.Sprintf("source backup %q not found", rs.Spec.BackupRef.Name))
			}
			return ctrl.Result{}, err
		}
		reason, err := verifyRestoreSource(ctx, r.apiReader(), &rs, &src)
		if err != nil {
			return ctrl.Result{}, err
		}
		if reason != "" {
			return r.fail(ctx, &rs, reason)
		}
		if src.Status.Phase == gameplanev1alpha1.BackupPhaseFailed || src.Annotations[backupSnapshotAbortAnnotation] == "true" || src.Annotations[backupCopyAbortAnnotation] != "" {
			// Terminal: a Failed backup will never grow a snapshotID, so
			// waiting would leave the Restore Pending forever.
			return r.fail(ctx, &rs, fmt.Sprintf(
				"source backup %q failed and has no usable snapshot: %s",
				rs.Spec.BackupRef.Name, src.Status.Message))
		}
		if src.Status.Phase != gameplanev1alpha1.BackupPhaseSucceeded || src.Status.SnapshotID == "" {
			// Source backup is not ready yet. Stay Pending.
			if rs.Status.Phase != gameplanev1alpha1.RestorePhasePending {
				rs.Status.Phase = gameplanev1alpha1.RestorePhasePending
				rs.Status.ObservedGeneration = rs.Generation
				if err := r.Status().Update(ctx, &rs); err != nil {
					return ctrl.Result{}, err
				}
			}
			return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
		}
		all, modeErr := recoveryCaptureMode(&src)
		if modeErr != nil {
			return r.fail(ctx, &rs, modeErr.Error())
		}
		if rs.Annotations == nil {
			rs.Annotations = map[string]string{}
		}
		mode := "legacy-primary"
		if all {
			mode = "all-data-v2"
		}
		rs.Annotations[restoreFormatAnnotation] = mode
		if uid, pinned := src.Annotations[accessDestinationUID]; pinned && src.Spec.Strategy != "volume-snapshot" {
			rs.Annotations[sourceDestinationUID] = uid
		}
		if err := r.Update(ctx, &rs); err != nil {
			return ctrl.Result{}, err
		}
		rs.Status.SnapshotID = src.Status.SnapshotID
		// From here the restore needs only this copy, not the Backup object.
		rs.Status.Source = restoreSourceOf(&src)
		if !all {
			markPrimaryRestoreRuntimeUnknown(&rs)
		}
		if src.Spec.Strategy == "volume-snapshot" {
			// Volume-snapshot restores stand up a brand-new server rather
			// than suspending and overwriting an existing one, so they skip
			// the Suspending phase entirely.
			rs.Status.Phase = gameplanev1alpha1.RestorePhaseRunning
		} else {
			rs.Status.Phase = gameplanev1alpha1.RestorePhaseSuspending
		}
		rs.Status.ObservedGeneration = rs.Generation
		if err := r.Status().Update(ctx, &rs); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
	}

	// Re-resolve the source Backup so we know its strategy on every pass
	// (the pin block above only runs once). Volume-snapshot restores never
	// touch an existing server — they provision a new one seeded from the
	// CSI snapshot — so they branch off here, before the suspend/Job flow.
	//
	// A restic restore that pinned its snapshot reads only its own copy of
	// the source (status.source) from then on, so deleting, or deleting and
	// recreating, the Backup can neither cancel nor redirect it. Restores
	// pinned before status.source existed, and CSI restores, still read the
	// Backup and fail when it disappears.
	var src gameplanev1alpha1.Backup
	if pinned := restoreSourceFromStatus(&rs); pinned != nil {
		src = *pinned
	} else if err := r.apiReader().Get(ctx, types.NamespacedName{Name: rs.Spec.BackupRef.Name, Namespace: rs.Namespace}, &src); err != nil {
		if apierrors.IsNotFound(err) {
			return r.fail(ctx, &rs, fmt.Sprintf("source backup %q disappeared", rs.Spec.BackupRef.Name))
		}
		return ctrl.Result{}, err
	}
	if !matchesAccessPin(rs.Annotations, accessBackupUID, &src) {
		return r.fail(ctx, &rs, "authorized source backup was replaced")
	}
	// Binding the target does not change the restore strategy. CSI's own
	// preparation path checks that binding before awaiting startup, repairing
	// references and enforcing the deadline on every subsequent reconcile.
	all, err := recoveryCaptureMode(&src)
	if err != nil {
		return r.fail(ctx, &rs, err.Error())
	}
	if !all && rs.Annotations[restoreFormatAnnotation] != "all-data-v2" && meta.FindStatusCondition(rs.Status.Conditions, "RuntimeCompatible") == nil {
		markPrimaryRestoreRuntimeUnknown(&rs)
		if err := r.Status().Update(ctx, &rs); err != nil {
			return ctrl.Result{}, err
		}
	}
	if rs.Annotations[restoreFormatAnnotation] == "all-data-v2" && src.Spec.Strategy == "volume-snapshot" {
		return r.fail(ctx, &rs, "recovery mode changed")
	}
	if src.Spec.Strategy == "volume-snapshot" {
		if src.Annotations[backupSnapshotAbortAnnotation] == "true" || src.Status.Phase != gameplanev1alpha1.BackupPhaseSucceeded || src.Status.SnapshotID != rs.Status.SnapshotID {
			return r.fail(ctx, &rs, "source CSI capture is no longer valid")
		}
		return r.reconcileVolumeSnapshotRestore(ctx, &rs, &src)
	}

	var gs gameplanev1alpha1.GameServer
	gsKey := types.NamespacedName{Name: rs.Spec.ServerRef.Name, Namespace: rs.Namespace}
	if err := r.apiReader().Get(ctx, gsKey, &gs); err != nil {
		if apierrors.IsNotFound(err) {
			return r.fail(ctx, &rs, fmt.Sprintf("target server %q not found", rs.Spec.ServerRef.Name))
		}
		return ctrl.Result{}, err
	}
	if !matchesAccessPin(rs.Annotations, accessServerUID, &gs) {
		return r.fail(ctx, &rs, "authorized destination server was replaced")
	}
	if !gs.DeletionTimestamp.IsZero() {
		return r.fail(ctx, &rs, "target server is being deleted")
	}
	if _, pinned := src.Annotations[accessDestinationUID]; pinned && rs.Status.Phase == gameplanev1alpha1.RestorePhaseSuspending {
		ok, err := readApprovedDestination(ctx, r.apiReader(), rs.Namespace, src.Spec.RepoRef, src.Annotations)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !ok {
			return r.fail(ctx, &rs, "source backup repository is no longer approved")
		}
	}
	// A panel restore cannot write the target's pre-restore files to the
	// source repository. Refuse a lost approval before claiming the target.
	var point recoveryPointSource
	if rs.Status.Phase == gameplanev1alpha1.RestorePhaseSuspending && r.PreRestoreRecoveryPoint && rs.Status.PreRestoreSnapshot == nil {
		point, err = r.resticRecoveryPointSource(ctx, &rs, &src, &gs)
		if err != nil {
			if errors.Is(err, errRefNotOwned) {
				return r.fail(ctx, &rs, err.Error())
			}
			return ctrl.Result{}, err
		}
	}
	if changed, err := r.preflightRecovery(ctx, &rs, &src, &gs); err != nil {
		return r.fail(ctx, &rs, err.Error())
	} else if changed {
		return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
	}
	changed, err := r.bindRestoreTarget(ctx, &rs, &gs)
	if err != nil {
		return ctrl.Result{}, err
	}
	if changed {
		return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
	}
	target, err := parseRestoreIdentity(rs.Annotations[restoreTargetAnnotation])
	if err != nil {
		return ctrl.Result{}, err
	}
	if target.Name != gs.Name || target.UID != gs.UID {
		return r.fail(ctx, &rs, "target server changed identity during restore")
	}
	claimed, err := r.claimRestoreTarget(ctx, &rs, &gs)
	if err != nil {
		if errors.Is(err, errLifecycleGenerationChanged) {
			return r.fail(ctx, &rs, err.Error())
		}
		return ctrl.Result{}, err
	}
	if !claimed {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	if rs.Status.Message != "" {
		rs.Status.Message = ""
		if err := r.Status().Update(ctx, &rs); err != nil {
			return ctrl.Result{}, err
		}
	}

	tmpl, _, err := volumeWorkerTemplate(ctx, r.apiReader(), &gs)
	if err != nil {
		return ctrl.Result{}, err
	}

	if rs.Status.Phase == gameplanev1alpha1.RestorePhaseSuspending {
		if rs.Status.RecoveryPlan == nil && gs.Status.Phase != gameplanev1alpha1.GameServerPhaseSuspended &&
			gs.Status.Phase != gameplanev1alpha1.GameServerPhaseStopped {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		// Recovery point of the data about to be replaced. It runs before the
		// stopped check below because its own Job mounts the volume read-only
		// until it finishes, and a Restore already Running never gets here.
		if r.PreRestoreRecoveryPoint && rs.Status.PreRestoreSnapshot == nil {
			proceed, res, err := r.reconcileRecoveryPoint(ctx, &rs, &gs, tmpl, point)
			if err != nil || !proceed {
				return res, err
			}
		}
		stopped, progressed, err := r.restoreTargetStopped(ctx, &gs)
		if err != nil {
			return ctrl.Result{}, err
		}
		if progressed {
			return ctrl.Result{RequeueAfter: time.Nanosecond}, nil
		}
		if !stopped {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		rs.Status.Phase = gameplanev1alpha1.RestorePhaseRunning
		if err := r.Status().Update(ctx, &rs); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
	}

	// src (the source Backup, with RepoRef for the Job env) was resolved
	// above before the volume-snapshot branch.
	backoff, deadline := resolveJobLimits(r.JobBackoffLimit, r.JobActiveDeadlineSeconds)
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "restore-" + rs.Name, Namespace: rs.Namespace}}
	err = r.apiReader().Get(ctx, client.ObjectKeyFromObject(job), job)
	if apierrors.IsNotFound(err) {
		// Recheck after transitioning to Running, including recovery from a
		// crash between status persistence and Job creation.
		stopped, progressed, err := r.restoreTargetStopped(ctx, &gs)
		if err != nil {
			return ctrl.Result{}, err
		}
		if progressed {
			return ctrl.Result{RequeueAfter: time.Nanosecond}, nil
		}
		if !stopped {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		if src.Spec.RepoRef == nil {
			return r.fail(ctx, &rs, "source backup has no restic repository")
		}
		if _, err := r.preflightRecovery(ctx, &rs, &src, &gs); err != nil {
			return r.fail(ctx, &rs, err.Error())
		}
		if rs.Status.RecoveryPlan != nil {
			if err := r.recoveryRestoreWritersDrained(ctx, &rs, &gs); err != nil {
				return r.fail(ctx, &rs, err.Error())
			}
		}
		job.Spec.BackoffLimit = &backoff
		job.Spec.ActiveDeadlineSeconds = &deadline
		job.Annotations = map[string]string{restoreTargetAnnotation: rs.Annotations[restoreTargetAnnotation]}
		job.Spec.Template.Labels = map[string]string{backupRestoreJobLabel: backupRestoreJobValue, restoreUIDLabel: string(rs.UID)}
		// The restore writes into the data volume as the server last set it up (spec 030, FR-011).
		appliedFSGroup, err := appliedBackupFSGroup(ctx, r.apiReader(), &gs, tmpl)
		if err != nil {
			return ctrl.Result{}, err
		}
		// It writes as the game's user, so restored files belong to the game again.
		runAs, err := appliedBackupRunAs(ctx, r.apiReader(), &gs, tmpl)
		if err != nil {
			return ctrl.Result{}, err
		}
		job.Spec.Template.Spec = r.buildRestorePodSpec(&rs, &src, tmpl, appliedFSGroup)
		runAs.apply(&job.Spec.Template.Spec)
		if err := applyRepoAccess(ctx, r.apiReader(), rs.Namespace, src.Spec.RepoRef.Name, src.Annotations, &job.Spec.Template.Spec, r.AgentImage, r.AgentImagePullPolicy); err != nil {
			if errors.Is(err, errRefNotOwned) || apierrors.IsNotFound(err) {
				return r.fail(ctx, &rs, "source backup repository is no longer approved")
			}
			return ctrl.Result{}, err
		}
		policy := r.GameWorkloadPolicy
		if err := policy.placeVolumeWorker(ctx, r.apiReader(), &gs, tmpl, &job.Spec.Template.Spec, policy.boundRecoveryTolerations()); err != nil {
			if apierrors.IsNotFound(err) {
				return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
			}
			var rejected workloadPolicyRejection
			if errors.As(err, &rejected) {
				return r.fail(ctx, &rs, rejected.Error())
			}
			return ctrl.Result{}, err
		}
		if err := r.prepareRecoveryRestorePod(ctx, &rs, &job.Spec.Template.Spec); err != nil {
			return r.fail(ctx, &rs, err.Error())
		}
		job.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyNever
		if err := controllerutil.SetControllerReference(&rs, job, r.Scheme); err != nil {
			return ctrl.Result{}, err
		}
		if rs.Status.RecoveryPlan == nil {
			// Legacy workers may write as soon as their Job is created.
			if err := stampRecoveryDataRevision(ctx, r.Client, r.apiReader(), &gs, restoreGuardAnnotation, restoreIdentityJSON(rs.Name, rs.UID)); err != nil {
				return ctrl.Result{}, err
			}
		}
		if err := r.Create(ctx, job); err != nil {
			if apierrors.IsAlreadyExists(err) {
				return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
			}
			return ctrl.Result{}, err
		}
	} else if err != nil {
		return ctrl.Result{}, err
	} else if !hasSoleController(job, &rs, "Restore") || job.Annotations[restoreTargetAnnotation] != rs.Annotations[restoreTargetAnnotation] {
		// Legacy Jobs have no pinned target identity or durable workload
		// fence. Cancel and drain owned workers rather than accept them.
		return r.fail(ctx, &rs, "restore Job does not belong to this Restore and target")
	}

	if ready, err := r.authorizeRecoveryRestore(ctx, &rs, &src, &gs, job); err != nil {
		return r.fail(ctx, &rs, err.Error())
	} else if !ready {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}
	switch {
	case job.Status.Succeeded > 0:
		busy, err := r.restoreWorkersLive(ctx, rs.Namespace, restoreIdentity{Name: rs.Name, UID: rs.UID}, false)
		if err != nil {
			return ctrl.Result{}, err
		}
		if busy {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		now := metav1.Now()
		rs.Status.Phase = gameplanev1alpha1.RestorePhaseSucceeded
		if rs.Status.StartTime == nil && job.Status.StartTime != nil {
			rs.Status.StartTime = job.Status.StartTime
		}
		if rs.Status.CompletionTime == nil {
			if job.Status.CompletionTime != nil {
				rs.Status.CompletionTime = job.Status.CompletionTime
			} else {
				rs.Status.CompletionTime = &now
			}
		}
		rs.Status.Conditions = upsertCondition(rs.Status.Conditions, metav1.Condition{
			Type:               "Completed",
			Status:             metav1.ConditionTrue,
			Reason:             "Succeeded",
			ObservedGeneration: rs.Generation,
		})
		if err := r.Status().Update(ctx, &rs); err != nil {
			return ctrl.Result{}, err
		}
		return r.cleanupRestore(ctx, &rs)

	case jobPermanentlyFailed(job):
		// Leave the server suspended; surface the failure.
		return r.fail(ctx, &rs, r.restoreJobFailure(ctx, job).Error())

	default:
		if rs.Status.StartTime == nil && job.Status.StartTime != nil {
			rs.Status.StartTime = job.Status.StartTime
			if err := r.Status().Update(ctx, &rs); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
}

// Preserve worker failure evidence in Restore status before cleanup deletes
// the Job and its Pods.
func (r *RestoreReconciler) restoreJobFailure(ctx context.Context, job *batchv1.Job) error {
	return errors.New(jobFailureSummary(ctx, r.apiReader(), job, "restore job reported Failed"))
}

func (r *RestoreReconciler) fail(ctx context.Context, rs *gameplanev1alpha1.Restore, msg string) (ctrl.Result, error) {
	msg = withRecoveryPointNote(rs, msg)
	now := metav1.Now()
	rs.Status.Phase = gameplanev1alpha1.RestorePhaseFailed
	rs.Status.Message = msg
	if rs.Status.CompletionTime == nil {
		rs.Status.CompletionTime = &now
	}
	rs.Status.Conditions = upsertCondition(rs.Status.Conditions, metav1.Condition{
		Type:               "Completed",
		Status:             metav1.ConditionFalse,
		Reason:             "Failed",
		Message:            msg,
		ObservedGeneration: rs.Generation,
	})
	if err := r.Status().Update(ctx, rs); err != nil {
		return ctrl.Result{}, err
	}
	return r.cleanupRestore(ctx, rs)
}

func (r *RestoreReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&gameplanev1alpha1.Restore{}).
		Owns(&batchv1.Job{}).
		Complete(r)
}

// buildRestorePodSpec mirrors backup_controller.buildBackupPodSpec but
// runs `restic restore <id>` and mounts the data PVC read-write.
func (r *RestoreReconciler) buildRestorePodSpec(
	rs *gameplanev1alpha1.Restore, src *gameplanev1alpha1.Backup, tmpl *gameplanev1alpha1.GameTemplate, appliedFSGroup ...*int64,
) corev1.PodSpec {
	nonRoot := true
	roRootFS := true
	noPrivEsc := false
	uid := int64(65532)
	spec := corev1.PodSpec{
		// restic never talks to the Kubernetes API: no token in a pod that
		// mounts the game volume read-write.
		AutomountServiceAccountToken: ptrTo(false),
		SecurityContext:              buildBackupPodSecurityContext(tmpl, appliedFSGroup...),
		Containers: []corev1.Container{{
			Name:                     "restic",
			TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
			Image:                    resticImageOrDefault(r.ResticImage),
			Resources:                auxiliaryResources(r.BackupResources, "100m", "128Mi"),
			// --target / restores each snapshot entry at its original
			// absolute path. The companion backup runs `restic backup
			// /data`, so the snapshot tree is rooted at /data/...; with
			// --target /data the path doubles to /data/data/marker.txt.
			//
			// --delete removes files under the restored paths that aren't
			// present in the snapshot. Without it, files created after the
			// snapshot (e.g. newer save files) survive the restore and the
			// server ends up loading data the snapshot never contained
			// (F-049) — the volume must match the snapshot exactly.
			// restic refuses to combine --delete with --target unless
			// --include or --exclude is also given ("this ensures that
			// you cannot accidentally delete the whole system"), since
			// otherwise the deletion walk isn't scoped and could touch
			// anything under --target. --include /data pins that scope
			// to the same subtree the companion backup captures, so the
			// restore both lands and prunes only inside /data.
			Args: []string{"restore", rs.Status.SnapshotID, "--target", "/", "--delete", "--include", "/data", "--retry-lock", "10m"},
			Env: []corev1.EnvVar{
				{Name: "RESTIC_REPOSITORY", ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: src.Spec.RepoRef.Name},
						Key:                  "repo",
					},
				}},
				{Name: "RESTIC_PASSWORD", ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: src.Spec.RepoRef.Name},
						Key:                  "password",
					},
				}},
				{Name: "XDG_CACHE_HOME", Value: "/tmp/restic-cache"},
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "data", MountPath: "/data"},
				{Name: "cache", MountPath: "/tmp"},
			},
			SecurityContext: &corev1.SecurityContext{
				RunAsNonRoot:             &nonRoot,
				RunAsUser:                &uid,
				ReadOnlyRootFilesystem:   &roRootFS,
				AllowPrivilegeEscalation: &noPrivEsc,
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
		}},
		Volumes: []corev1.Volume{
			{
				Name: "data",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: rs.Spec.ServerRef.Name + "-data",
					},
				},
			},
			{
				Name:         "cache",
				VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
			},
		},
	}
	if rs.Status.RecoveryPlan != nil {
		recoveryWorkerVolumes(&spec, rs.Status.RecoveryPlan.Volumes, false)
		addRecoveryBuildReader(&spec, r.AgentImage, r.AgentImagePullPolicy, false)
		// Restore the archive subtree itself so restic never applies the
		// archived /volumes ancestor metadata to the read-only container root.
		// Includes are relative to that subtree; physical PVC paths stay fixed.
		args := []string{"restore", rs.Status.SnapshotID + ":/volumes", "--target", "/volumes", "--delete", "--retry-lock", "10m"}
		for _, v := range rs.Status.RecoveryPlan.Volumes {
			if v.Included {
				args = append(args, "--include", "/"+v.LogicalName)
			}
		}
		spec.Containers[0].Args = args
	}
	return spec
}
