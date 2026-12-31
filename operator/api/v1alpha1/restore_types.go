package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RestorePhase is a high-level state for a Restore job.
// +kubebuilder:validation:Enum=Pending;Receiving;AwaitingConfirmation;Suspending;Running;Resuming;Succeeded;Failed
type RestorePhase string

// RestorePhase constants define the possible values for a Restore's phase.
const (
	RestorePhasePending RestorePhase = "Pending"
	// RestorePhaseReceiving: an upload restore is receiving and checking its archive (spec 041).
	RestorePhaseReceiving RestorePhase = "Receiving"
	// RestorePhaseAwaitingConfirmation: an upload restore passed its checks and waits for the user.
	RestorePhaseAwaitingConfirmation RestorePhase = "AwaitingConfirmation"
	RestorePhaseSuspending           RestorePhase = "Suspending"
	RestorePhaseRunning              RestorePhase = "Running"
	RestorePhaseResuming             RestorePhase = "Resuming"
	RestorePhaseSucceeded            RestorePhase = "Succeeded"
	RestorePhaseFailed               RestorePhase = "Failed"
)

// RestoreSpec is the desired state of a one-shot restore.
// +kubebuilder:validation:XValidation:rule="has(self.backupRef) != has(self.upload)",message="exactly one of backupRef and upload is required"
// +kubebuilder:validation:XValidation:rule="has(self.backupRef) == has(oldSelf.backupRef) && has(self.upload) == has(oldSelf.upload)",message="restore source cannot change"
type RestoreSpec struct {
	// BackupRef is the source Backup. Exactly one of backupRef and upload is set.
	// Must live in the same namespace
	// and have status.phase=Succeeded with a non-empty snapshotID.
	// +optional
	BackupRef *LocalObjectRef `json:"backupRef,omitempty"`

	// ServerRef is the target GameServer.
	//
	// For restic-snapshot backups the target must already exist; it is
	// suspended and its data volume is overwritten in place (it may be a
	// pre-created empty server, restoring into a fresh server).
	//
	// For volume-snapshot backups the target must NOT already exist: the
	// restore provisions a brand-new GameServer under this name, copying
	// the original server's spec and seeding its data volume from the CSI
	// snapshot. The original server is never touched.
	ServerRef LocalObjectRef `json:"serverRef"`

	// Upload restores the target from an uploaded archive instead of a Backup
	// (spec 041). The archive is checked on a temporary staging volume and
	// copied over the target only after the user confirms; it is not kept.
	// +optional
	Upload *RestoreUpload `json:"upload,omitempty"`
}

// RestoreUpload describes an uploaded archive (spec 041 OD-3 to OD-5).
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.confirmed) || !oldSelf.confirmed || (has(self.confirmed) && self.confirmed)",message="confirmed cannot be cleared"
// +kubebuilder:validation:XValidation:rule="self.fileName == oldSelf.fileName && self.format == oldSelf.format && self.declaredBytes == oldSelf.declaredBytes && (has(self.confirmedTemplate) == has(oldSelf.confirmedTemplate)) && (!has(self.confirmedTemplate) || self.confirmedTemplate == oldSelf.confirmedTemplate)",message="upload fields other than confirmed and dropTopFolder are immutable"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.confirmed) || !oldSelf.confirmed || (has(self.dropTopFolder) == has(oldSelf.dropTopFolder) && (!has(self.dropTopFolder) || self.dropTopFolder == oldSelf.dropTopFolder))",message="dropTopFolder cannot change after confirmation"
type RestoreUpload struct {
	// FileName as uploaded, for audit and display only.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	FileName string `json:"fileName"`
	// +kubebuilder:validation:Enum=tar.gz;zip
	Format string `json:"format"`
	// DeclaredBytes is the Content-Length the API accepted.
	// +kubebuilder:validation:Minimum=1
	DeclaredBytes int64 `json:"declaredBytes"`
	// ConfirmedTemplate is the GameTemplate the user said a plain archive
	// (no Gameplane manifest) is for (OD-4). Required for plain archives.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	ConfirmedTemplate string `json:"confirmedTemplate,omitempty"`
	// DropTopFolder is the user's choice for a plain archive whose files all
	// sit in one top folder (status.upload.topFolder): true copies the
	// folder's contents to the top of the data volume, false or unset keeps
	// the folder. It is set together with confirmed and ignored when the
	// archive has no top folder.
	// +optional
	DropTopFolder *bool `json:"dropTopFolder,omitempty"`
	// Confirmed is set by the user after reviewing status.upload. It can
	// only change from false to true.
	// +optional
	Confirmed bool `json:"confirmed,omitempty"`
}

// ArchiveManifestSummary is the part of an archive manifest shown before
// confirmation.
type ArchiveManifestSummary struct {
	// +optional
	Runtime *RecoveryRuntimeIdentity `json:"runtime,omitempty"`
	// +optional
	FormatVersion int32 `json:"formatVersion,omitempty"`
	// +optional
	Cluster string `json:"cluster,omitempty"`
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// +optional
	ServerName string `json:"serverName,omitempty"`
	// +optional
	ServerUID string `json:"serverUID,omitempty"`
	// +optional
	TemplateName string `json:"templateName,omitempty"`
	// +optional
	TemplateRevision string `json:"templateRevision,omitempty"`
	// +optional
	GameVersion string `json:"gameVersion,omitempty"`
	// +optional
	CapturedAt *metav1.Time `json:"capturedAt,omitempty"`
	// +optional
	Volumes []string `json:"volumes,omitempty"`
}

// RestoreUploadStatus reports the receive and check result of an upload restore.
type RestoreUploadStatus struct {
	// Kind is "gameplane" (manifest found) or "plain".
	// +optional
	Kind string `json:"kind,omitempty"`
	// +optional
	Manifest *ArchiveManifestSummary `json:"manifest,omitempty"`
	// +optional
	UnpackedBytes int64 `json:"unpackedBytes,omitempty"`
	// TopFolder is the single folder that holds every file of a plain
	// archive, or empty when there is none. The user chooses before
	// confirming whether to keep it (spec.upload.dropTopFolder).
	// +kubebuilder:validation:MaxLength=255
	// +optional
	TopFolder string `json:"topFolder,omitempty"`
	// StagingClaimName is the temporary PVC (OD-7); deleted when the restore
	// ends, unless the safety copy on it is kept (spec 048).
	// +optional
	StagingClaimName string `json:"stagingClaimName,omitempty"`
	// ReceiverService is the ClusterIP Service the API or gateway streams the upload to.
	// +optional
	ReceiverService string `json:"receiverService,omitempty"`
	// ReceivedAt is when the whole file reached the staging volume.
	// +optional
	ReceivedAt *metav1.Time `json:"receivedAt,omitempty"`
	// Warnings are shown before confirmation (older game version, zip permission reset).
	// +optional
	Warnings []string `json:"warnings,omitempty"`
	// SafetyCopy is the copy of the server's old data taken on the staging
	// claim before any volume is replaced (spec 048). Absent until the copy
	// starts.
	// +optional
	SafetyCopy *RestoreSafetyCopyStatus `json:"safetyCopy,omitempty"`
}

// RestoreRecoveryPlan pins a validated target mapping before any power mutation.
type RestoreRecoveryPlan struct {
	// Runtime records the target evidence available before copying.
	// +optional
	Runtime *RecoveryRuntimeIdentity `json:"runtime,omitempty"`
	// RuntimeCompatibility is Unknown when either the image or installed build lacks evidence.
	// +kubebuilder:validation:Enum=Unknown;Verified;Mismatch
	// +optional
	RuntimeCompatibility string `json:"runtimeCompatibility,omitempty"`
	// Admitted power intent is informational; cleanup never overwrites newer user intent.
	AdmittedSuspend bool `json:"admittedSuspend"`
	// +optional
	AdmittedIdle       string `json:"admittedIdle,omitempty"`
	AdmittedGeneration int64  `json:"admittedGeneration"`

	BackupUID        string                 `json:"backupUID"`
	ManifestDigest   string                 `json:"manifestDigest"`
	TargetUID        string                 `json:"targetUID"`
	TemplateRevision string                 `json:"templateRevision"`
	GameVersion      string                 `json:"gameVersion"`
	Volumes          []BackupVolumeCoverage `json:"volumes"`
}

// RestorePreRestoreSnapshot is the recovery point the operator takes of a
// target's current data before a restore writes to it: restic restores, and
// upload restores when the server or its namespace has a usable repository.
type RestorePreRestoreSnapshot struct {
	// SnapshotID is the restic snapshot of the target's data from before this
	// restore. It carries the tags gameplane, gameplane-pre-restore and
	// restore-uid-<restore UID>.
	// +kubebuilder:validation:MinLength=1
	SnapshotID string `json:"snapshotID"`
	// RepoSecretName names the Secret, in the Restore's namespace, that holds
	// the repository the snapshot is stored in: the source Backup's
	// repository, or for an upload restore the server's own backup repository
	// (spec.backupPolicy.repoRef) or else the namespace's backup destination.
	// +kubebuilder:validation:MinLength=1
	RepoSecretName string `json:"repoSecretName"`
	// TakenAt is when the recovery point finished. The operator forgets the
	// snapshot after the configured number of days from then
	// (backups.preRestoreRecoveryPoint.keepDays).
	// +optional
	TakenAt *metav1.Time `json:"takenAt,omitempty"`
}

// RestoreSource is what a restic Restore keeps from its source Backup when it
// pins status.snapshotID. From then on the restore reads these instead of the
// Backup, so deleting the Backup (and the 45-minute cap of its snapshot forget) no
// longer cancels it. CSI restores do not use it: their VolumeSnapshot is
// garbage-collected with the Backup.
type RestoreSource struct {
	// BackupUID is the UID of the source Backup when the snapshot was pinned.
	// +optional
	BackupUID string `json:"backupUID,omitempty"`
	// RepoSecretName names the Secret that holds the restic repository
	// (the Backup's spec.repoRef.name).
	// +kubebuilder:validation:MinLength=1
	RepoSecretName string `json:"repoSecretName"`
	// VolumePolicy is the Backup's spec.volumePolicy.
	// +optional
	VolumePolicy string `json:"volumePolicy,omitempty"`
	// CaptureFormat is the Backup's capture-format annotation, if any.
	// +optional
	CaptureFormat string `json:"captureFormat,omitempty"`
	// CaptureManifest is the Backup's status.captureManifest, if any.
	// +optional
	CaptureManifest *BackupCaptureManifest `json:"captureManifest,omitempty"`
}

// RestoreStatus is the observed state of a Restore.
type RestoreStatus struct {
	// +optional
	RecoveryPlan *RestoreRecoveryPlan `json:"recoveryPlan,omitempty"`

	// Upload is set for upload restores (spec 041).
	// +optional
	Upload *RestoreUploadStatus `json:"upload,omitempty"`

	// +optional
	Phase RestorePhase `json:"phase,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// SnapshotID is the restic snapshot used. Resolved from the
	// referenced Backup at Pending → Suspending transition and pinned
	// here so retention can't surprise us mid-run.
	// +optional
	SnapshotID string `json:"snapshotID,omitempty"`

	// Source is the copy of what a restic restore needs from its source
	// Backup, recorded together with snapshotID. Absent for CSI and upload
	// restores and for restores pinned before this field existed; those still
	// need the Backup (upload restores have none).
	// +optional
	Source *RestoreSource `json:"source,omitempty"`

	// PreRestoreSnapshot is the recovery point taken of the target's current
	// data before the restore wrote to it. Set once the recovery point
	// succeeded; the restore Job (or upload copy Pod) is created only after
	// that. The RecoveryPoint condition says when none was taken.
	// +optional
	PreRestoreSnapshot *RestorePreRestoreSnapshot `json:"preRestoreSnapshot,omitempty"`

	// StartTime / CompletionTime bracket the actual restore Job.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// Message is a human-readable reason when Phase=Failed.
	// +optional
	Message string `json:"message,omitempty"`

	// Conditions carry detailed state transitions.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=rs
// +kubebuilder:printcolumn:name="Backup",type=string,JSONPath=`.spec.backupRef.name`
// +kubebuilder:printcolumn:name="Server",type=string,JSONPath=`.spec.serverRef.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Completed",type=date,JSONPath=`.status.completionTime`
// +kubebuilder:subresource:status

// Restore represents a one-shot restore of a Backup's snapshot into a
// GameServer's data volume. The target server is suspended for the
// duration of the restore Job and resumed on success.
type Restore struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   RestoreSpec   `json:"spec,omitempty"`
	Status RestoreStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// RestoreList is a list of Restores.
type RestoreList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Restore `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Restore{}, &RestoreList{})
}

// RestoreSafetyCopyPhase is where the safety copy of an upload restore is.
// +kubebuilder:validation:Enum=Taking;Copying;RollingBack;RolledBack;Kept;Lost;Removed
type RestoreSafetyCopyPhase string

// Safety copy phases: Taking while the copy Pod runs (safety copy and
// replace), RollingBack while rollback Pods put the old data back,
// RolledBack and Removed after a failed or a successful restore that needs
// no old data kept, Kept when the staging claim was kept with it.
const (
	SafetyCopyTaking      RestoreSafetyCopyPhase = "Taking"
	SafetyCopyCopying     RestoreSafetyCopyPhase = "Copying"
	SafetyCopyRollingBack RestoreSafetyCopyPhase = "RollingBack"
	SafetyCopyRolledBack  RestoreSafetyCopyPhase = "RolledBack"
	SafetyCopyKept        RestoreSafetyCopyPhase = "Kept"
	// SafetyCopyLost: putting the old data back failed and the staging
	// claim that held it is gone, so the data may be partly replaced.
	SafetyCopyLost RestoreSafetyCopyPhase = "Lost"
	SafetyCopyRemoved     RestoreSafetyCopyPhase = "Removed"
)

// SafetyCopyVolumeState mirrors the copy worker's journal for one volume.
// +kubebuilder:validation:Enum=Saving;Saved;Replacing;Replaced;Restoring;Restored
type SafetyCopyVolumeState string

// Volume states of the safety copy journal, in order: the old data is
// saved, the volume replaced, and on a roll-back restored.
const (
	SafetyCopyVolumeSaving    SafetyCopyVolumeState = "Saving"
	SafetyCopyVolumeSaved     SafetyCopyVolumeState = "Saved"
	SafetyCopyVolumeReplacing SafetyCopyVolumeState = "Replacing"
	SafetyCopyVolumeReplaced  SafetyCopyVolumeState = "Replaced"
	SafetyCopyVolumeRestoring SafetyCopyVolumeState = "Restoring"
	SafetyCopyVolumeRestored  SafetyCopyVolumeState = "Restored"
)

// SafetyCopyVolume is the safety copy state of one target volume.
type SafetyCopyVolume struct {
	// Name is the logical volume name ("primary" or an extra volume).
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// State is the volume's last known journal state.
	State SafetyCopyVolumeState `json:"state"`
}

// RestoreSafetyCopyStatus reports the safety copy of an upload restore
// (spec 048). The journal on the staging claim stays the source of truth.
type RestoreSafetyCopyStatus struct {
	// Phase is where the safety copy is.
	// +optional
	Phase RestoreSafetyCopyPhase `json:"phase,omitempty"`
	// Volumes holds one entry per target volume the worker reported.
	// +kubebuilder:validation:MaxItems=6
	// +listType=map
	// +listMapKey=name
	// +optional
	Volumes []SafetyCopyVolume `json:"volumes,omitempty"`
	// RollbackAttempts counts the roll-back Pods the operator started. The
	// copy Pod's own roll-back is not counted.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=3
	// +optional
	RollbackAttempts int32 `json:"rollbackAttempts,omitempty"`
	// LastRollbackError is the last roll-back failure.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	LastRollbackError string `json:"lastRollbackError,omitempty"`
	// KeptClaimName is the staging claim kept with the old data, set only in
	// phase Kept.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	KeptClaimName string `json:"keptClaimName,omitempty"`
	// KeepUntil is when the kept claim is deleted. Absent while kept until an
	// admin deletes it.
	// +optional
	KeepUntil *metav1.Time `json:"keepUntil,omitempty"`
}
