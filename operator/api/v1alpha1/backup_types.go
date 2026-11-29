package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// BackupPhase is a high-level state for a Backup job.
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed
type BackupPhase string

// BackupPhase constants define the possible values for a Backup's phase.
const (
	BackupPhasePending   BackupPhase = "Pending"
	BackupPhaseRunning   BackupPhase = "Running"
	BackupPhaseSucceeded BackupPhase = "Succeeded"
	BackupPhaseFailed    BackupPhase = "Failed"
)

// BackupFinalizer blocks deletion until copy workers have drained and any
// matching unquiesce has completed. Every Backup carries it, including raw
// copies and CSI snapshots, so deletion cannot release shared lifecycle
// ownership while a copy is still using the target. See finalizeDelete.
const BackupFinalizer = "gameplane.local/backup-finalizer"

// BackupSnapshotFinalizer blocks the deletion of a restic-strategy Backup until
// the operator has run `restic forget --prune` for the Backup's snapshot (or has
// given up after a bounded wait and left the snapshot in the repository). Without
// it, deleting a Backup — by hand, through the API, or via BackupSchedule
// retention — orphans its snapshot forever. Added to every Backup that has a
// repoRef and a non-volume-snapshot strategy; volume-snapshot Backups need none
// because their VolumeSnapshot is garbage-collected through its owner reference.
// See backup_forget.go's finalizeSnapshot.
const BackupSnapshotFinalizer = "gameplane.local/backup-snapshot-finalizer"

// BackupSpec is the desired state of a one-shot backup.
// +kubebuilder:validation:XValidation:rule="self.strategy == 'volume-snapshot' || has(self.repoRef)",message="repoRef is required for the restic-snapshot strategy"
// +kubebuilder:validation:XValidation:rule="self.strategy != 'volume-snapshot' || ((!has(self.powerPolicy) || self.powerPolicy == 'preserve') && (!has(self.volumePolicy) || self.volumePolicy == 'primary-only'))",message="stopped and all-data policies require restic-snapshot"
type BackupSpec struct {
	// Origin records which BackupSchedule generated this Backup and which
	// GameServer it captured, by UID. The schedule controller sets it when it
	// fires and it can never change afterwards. Retention and the Replace
	// concurrency policy act only on Backups whose origin matches the live
	// schedule and server, so a schedule or server recreated under the same
	// name can never prune or cancel its predecessor's Backups. Absent on
	// manual Backups and on scheduled Backups created before this field
	// existed; those are never pruned automatically. Immutability is enforced
	// on the Backup root, so dropping the whole spec cannot bypass it.
	// +optional
	Origin *BackupOrigin `json:"origin,omitempty"`

	// PowerPolicy preserves power by default; stop-copy-restart temporarily stops under lifecycle ownership.
	// +kubebuilder:validation:Enum=preserve;stop-copy-restart
	// +optional
	PowerPolicy string `json:"powerPolicy,omitempty"`
	// VolumePolicy captures primary-only by default; all-data includes classified persistent data.
	// +kubebuilder:validation:Enum=primary-only;all-data
	// +optional
	VolumePolicy string `json:"volumePolicy,omitempty"`

	// ServerRef is the GameServer whose data volume should be backed up.
	ServerRef LocalObjectRef `json:"serverRef"`

	// RepoRef points at a Secret containing the restic repository URL
	// and credentials. See docs for the expected key layout. Required for
	// the restic-snapshot strategy; ignored (and may be omitted) for
	// volume-snapshot, which captures a CSI snapshot instead of using restic.
	// +optional
	RepoRef *SecretKeySelector `json:"repoRef,omitempty"`

	// Strategy controls how the data is captured.
	// - "restic-snapshot" (default): run restic against the PVC mount
	// - "volume-snapshot": use a CSI VolumeSnapshot instead of restic
	// +kubebuilder:validation:Enum=restic-snapshot;volume-snapshot
	// +kubebuilder:default=restic-snapshot
	// +optional
	Strategy string `json:"strategy,omitempty"`

	// VolumeSnapshotClassName names the VolumeSnapshotClass to use when
	// Strategy=volume-snapshot. Empty selects the cluster's default
	// snapshot class. Ignored for restic-snapshot.
	// +kubebuilder:validation:MaxLength=253
	// +optional
	VolumeSnapshotClassName *string `json:"volumeSnapshotClassName,omitempty"`

	// Quiesce, when true, asks the agent to flush/pause the game before
	// the snapshot (via RCON "save-all" or game-specific hook) and
	// resume after. Requires an agent that supports the game.
	//
	// No `omitempty`: the CRD default is true, so an `omitempty` tag would
	// let the typed client silently drop an explicit `false` on the wire
	// (Go's zero value for bool), and the apiserver would re-apply the
	// `true` default — silently re-enabling quiesce for a user/schedule
	// that explicitly disabled it. Do not add it back.
	// +kubebuilder:default=true
	// +optional
	Quiesce bool `json:"quiesce"`

	// Tags are attached to the restic snapshot for filtering.
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// BackupOrigin is the immutable provenance of a scheduled Backup.
type BackupOrigin struct {
	// ScheduleName is the BackupSchedule's name when it fired.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	ScheduleName string `json:"scheduleName"`

	// ScheduleUID is the UID of the BackupSchedule that fired.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	ScheduleUID string `json:"scheduleUID"`

	// ServerUID is the UID of the GameServer named by spec.serverRef when the
	// schedule fired. Empty when that server did not exist at the time; such
	// a Backup is never pruned automatically.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	ServerUID string `json:"serverUID,omitempty"`
}

// LocalObjectRef references a namespaced object by name only. Assumed
// to live in the same namespace as the referring object.
type LocalObjectRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// BackupStatus is the observed state of a Backup.
type BackupStatus struct {
	// CaptureManifest is recorded once, before the first capture worker starts.
	// It describes persistent-volume coverage independently of copy success.
	// Missing on pre-upgrade backups; never reconstruct it from current layout.
	// +optional
	CaptureManifest *BackupCaptureManifest `json:"captureManifest,omitempty"`

	// +optional
	Phase BackupPhase `json:"phase,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// StartTime / CompletionTime bracket the actual backup run.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// SnapshotID is the restic snapshot ID (or CSI VolumeSnapshot name)
	// for use in restore operations.
	// +optional
	SnapshotID string `json:"snapshotID,omitempty"`

	// VolumeSnapshotContentName is the cluster-scoped VolumeSnapshotContent
	// bound to status.snapshotID, recorded once the VolumeSnapshot reports
	// readyToUse. Restore checks it to confirm the snapshot actually bound
	// before standing up a new server. Empty for restic-snapshot backups.
	// +optional
	VolumeSnapshotContentName string `json:"volumeSnapshotContentName,omitempty"`

	// Size is the logical size reported by the driver (total bytes processed
	// for Restic, restore size for a CSI snapshot).
	// +optional
	Size *resource.Quantity `json:"size,omitempty"`

	// BytesAdded is the packed data Restic added during this backup. Zero
	// is a measured result. CSI and older Restic summaries omit this field.
	// +optional
	BytesAdded *resource.Quantity `json:"bytesAdded,omitempty"`

	// DataSize is the size of the server's data when the backup was
	// captured: Restic's total bytes processed, or the agent's game data
	// directory usage for a CSI snapshot. Absent means unknown; it is never
	// the volume capacity.
	// +optional
	DataSize *resource.Quantity `json:"dataSize,omitempty"`

	// Message is a human-readable reason when Phase=Failed.
	// +optional
	Message string `json:"message,omitempty"`

	// Conditions carry detailed state transitions.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// RecoveryRuntimeIdentity identifies the writer independently of the template version.
// Missing observations are unknown, including in older recovery manifests.
type RecoveryRuntimeIdentity struct {
	// Image is the game container's image reference, including a server override.
	Image string `json:"image,omitempty"`
	// ImageID is the runtime's opaque image identifier for the observed game container.
	ImageID string `json:"imageID,omitempty"`
	// GameBuild identifies the installed game independently of its wrapper image.
	GameBuild string `json:"gameBuild,omitempty"`
}

// BackupCaptureManifest pins the layout and quiesce result at capture admission.
// Recorded coverage does not imply a successful or complete server backup.
type BackupCaptureManifest struct {
	// FormatVersion 2 uses validated disjoint roots. Absent means legacy /data.
	// +optional
	FormatVersion int32 `json:"formatVersion,omitempty"`
	// +optional
	VolumePolicy string `json:"volumePolicy,omitempty"`
	// +optional
	TemplateName string `json:"templateName,omitempty"`
	// +optional
	TemplateRevision string `json:"templateRevision,omitempty"`
	// +optional
	GameVersion string `json:"gameVersion,omitempty"`
	// Runtime records the game image and available installed-build evidence.
	// +optional
	Runtime *RecoveryRuntimeIdentity `json:"runtime,omitempty"`

	// State is Recorded for new captures, LegacyUnknown for an existing worker
	// whose original layout was never recorded.
	// +kubebuilder:validation:Enum=Recorded;LegacyUnknown
	State string `json:"state"`
	// +optional
	RecordedAt *metav1.Time `json:"recordedAt,omitempty"`
	// +optional
	ServerUID string `json:"serverUID,omitempty"`
	// +optional
	Strategy string `json:"strategy,omitempty"`
	// LayoutSource identifies the frozen workload used for mount paths.
	// +optional
	LayoutSource string `json:"layoutSource,omitempty"`
	// QuiesceOutcome records verified-freeze, already-stopped, flush-only or
	// a weaker observation independently of copy success. Historical confirmed
	// records lack pod-bound proof of a write freeze.
	// +optional
	QuiesceOutcome string `json:"quiesceOutcome,omitempty"`
	// +optional
	Volumes []BackupVolumeCoverage `json:"volumes,omitempty"`
}

// BackupVolumeCoverage describes one persistent claim. Extra and loader/mod
// claims remain uncovered even when mounted beneath the primary data directory.
type BackupVolumeCoverage struct {
	// LogicalName identifies the primary, declared extra, or active loader volume.
	// +optional
	LogicalName string `json:"logicalName,omitempty"`
	// SnapshotRoot is the explicit disjoint archive root; never a glob.
	// +optional
	SnapshotRoot string `json:"snapshotRoot,omitempty"`
	// RecoveryPrerequisite explains excluded content that must be reconstructed.
	// +optional
	RecoveryPrerequisite string `json:"recoveryPrerequisite,omitempty"`

	ClaimName string `json:"claimName"`
	// ClaimUID is empty if the claim did not yet exist at admission.
	// +optional
	ClaimUID string `json:"claimUID,omitempty"`
	// +optional
	MountPaths []string `json:"mountPaths,omitempty"`
	Included   bool     `json:"included"`
	// Classification records the module/server declaration at admission;
	// it does not prove that the volume can actually be reconstructed.
	// +kubebuilder:validation:Enum=data;rebuildable;unclassified
	Classification string `json:"classification"`
	CoverageReason string `json:"reason"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=bk
// +kubebuilder:printcolumn:name="Server",type=string,JSONPath=`.spec.serverRef.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Size",type=string,JSONPath=`.status.size`
// +kubebuilder:printcolumn:name="Completed",type=date,JSONPath=`.status.completionTime`
// +kubebuilder:subresource:status

// Backup represents a one-shot backup of a GameServer's data volume.
// Recurring backups are expressed as BackupSchedules, which create
// Backup objects over time.
// spec.origin is set only at creation: an update may not add, change or remove
// it, including by removing the whole spec.
// +kubebuilder:validation:XValidation:rule="(has(oldSelf.spec) && has(oldSelf.spec.origin)) == (has(self.spec) && has(self.spec.origin)) && (!has(oldSelf.spec) || !has(oldSelf.spec.origin) || self.spec.origin == oldSelf.spec.origin)",message="spec.origin can only be set when the Backup is created and is immutable"
type Backup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BackupSpec   `json:"spec,omitempty"`
	Status BackupStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BackupList is a list of Backups.
type BackupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Backup `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Backup{}, &BackupList{})
}
