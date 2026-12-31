package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ModuleSpec is the user-facing install request for a module. The
// reconciler pulls the referenced OCI artifact and materializes a
// GameTemplate owned by this Module.
type ModuleSpec struct {
	// Source references the ModuleSource this module is pulled from.
	// +kubebuilder:validation:Required
	Source corev1.LocalObjectReference `json:"source"`

	// Name is the module's logical name within the source. Must match
	// one of Source.spec.modules[].name. The created GameTemplate is
	// always named after the Module's metadata.name (not this field), so
	// a single module can be installed twice under different names.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Version pins a specific bundle version (semver). When empty the
	// reconciler tracks the source's LatestVersion and re-pulls when a
	// new version appears.
	// +optional
	Version string `json:"version,omitempty"`

	// AcceptedVersion confirms the important release notes of every version up
	// to and including this one (semver). It only matters while version is
	// empty: a module that follows its source waits before a version with an
	// important note until this field covers it.
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`
	// +optional
	AcceptedVersion string `json:"acceptedVersion,omitempty"`

	// Digest, when set, pins the exact bundle content (an OCI manifest
	// digest like "sha256:…", "git:<sha>", or a sha256 content hash).
	// Install fails with a DigestMismatch if the resolved bundle's digest
	// differs, defeating a tag that was moved to point at new content.
	// +optional
	Digest string `json:"digest,omitempty"`
}

// ModuleStatus reports the state of a module install.
type ModuleStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Phase is a coarse, UI-friendly summary.
	//
	//   - Pending: source not yet indexed, or version unresolved
	//   - Pulling: artifact pull in progress
	//   - Ready:   GameTemplate is current with the desired bundle
	//   - Failed:  see Conditions / LastError
	// +kubebuilder:validation:Enum=Pending;Pulling;Ready;Failed
	// +optional
	Phase string `json:"phase,omitempty"`

	// AppliedVersion is the bundle version currently materialized into
	// the GameTemplate. May lag spec.version during reconcile.
	// +optional
	AppliedVersion string `json:"appliedVersion,omitempty"`

	// AppliedDigest is the OCI manifest digest of the bundle that
	// produced the current GameTemplate, for auditability.
	// +optional
	AppliedDigest string `json:"appliedDigest,omitempty"`

	// VerifiedDigest is the bundle digest that was actually
	// signature-checked by cosign.Verify, recorded at install time. Empty
	// when the source declared no verify policy (nothing to check) or when
	// the Module was installed before this field existed. The UI shows its
	// solid "verified" badge only when this is set — never from the
	// source's current policy alone, which could have been added after
	// this Module was installed.
	// +optional
	VerifiedDigest string `json:"verifiedDigest,omitempty"`

	// VerifyPolicy is the verification mode ("keyed" or "keyless") that
	// produced VerifiedDigest. Empty whenever VerifiedDigest is empty.
	// +kubebuilder:validation:Enum=keyed;keyless
	// +optional
	VerifyPolicy string `json:"verifyPolicy,omitempty"`

	// AppliedTemplate is the name of the GameTemplate this Module owns.
	// Equal to Module.metadata.name on success.
	// +optional
	AppliedTemplate string `json:"appliedTemplate,omitempty"`

	// PreviousVersion is the version that was applied before the current
	// AppliedVersion. It records the last-known-good to roll back to (by
	// re-pinning spec.version) and is updated only when AppliedVersion
	// actually changes. A failed upgrade leaves AppliedVersion — and so the
	// running GameTemplate — untouched, so this is not overwritten then.
	// +optional
	PreviousVersion string `json:"previousVersion,omitempty"`

	// PreviousDigest is the bundle digest that backed PreviousVersion.
	// +optional
	PreviousDigest string `json:"previousDigest,omitempty"`

	// HeldUpdate is the newer version that waits for a confirmation because of
	// its release notes. Absent when nothing waits.
	// +optional
	HeldUpdate *HeldModuleUpdate `json:"heldUpdate,omitempty"`

	// LastError is a short human-readable message for the most recent
	// failed reconcile. Cleared on success.
	// +optional
	LastError string `json:"lastError,omitempty"`

	// Conditions tracks Ready, Pulling, and any uninstall blockers.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchMergeKey:"type" patchStrategy:"merge"`
}

// HeldModuleUpdate is an offered version that a following Module does not
// install by itself. Setting spec.acceptedVersion to it, or pinning
// spec.version, releases it.
type HeldModuleUpdate struct {
	// Version is the version that waits.
	Version string `json:"version"`

	// Digest is the bundle digest of that version.
	// +optional
	Digest string `json:"digest,omitempty"`

	// Reason is ImportantNotes, or NotesInvalid when the release notes cannot
	// be read.
	// +kubebuilder:validation:Enum=ImportantNotes;NotesInvalid
	Reason string `json:"reason"`

	// ImportantVersions lists the versions with an unconfirmed important note,
	// newest first.
	// +kubebuilder:validation:MaxItems=50
	// +optional
	ImportantVersions []string `json:"importantVersions,omitempty"`
}

// Reasons of a held update, also used by the UpdateHeld condition.
const (
	HeldImportantNotes = "ImportantNotes"
	HeldNotesInvalid   = "NotesInvalid"
)

// Module phases.
const (
	ModulePhasePending = "Pending"
	ModulePhasePulling = "Pulling"
	ModulePhaseReady   = "Ready"
	ModulePhaseFailed  = "Failed"
)

// Module verify-policy modes, recorded to status.verifyPolicy. Mirrors the
// two branches VerifySpec allows (exactly one of key/keyless).
const (
	ModuleVerifyModeKeyed   = "keyed"
	ModuleVerifyModeKeyless = "keyless"
)

// Module condition types.
const (
	ModuleConditionReady   = "Ready"
	ModuleConditionPulling = "Pulling"
	// ModuleConditionUpdateHeld is True while status.heldUpdate is set and
	// absent otherwise.
	ModuleConditionUpdateHeld = "UpdateHeld"
)

// ModuleFinalizer guards delete while a GameServer references the
// module's GameTemplate.
const ModuleFinalizer = "gameplane.local/module-finalizer"

// Labels stamped on the materialized GameTemplate so the API + UI can
// distinguish module-managed templates from manually-applied ones.
const (
	LabelManagedBy     = "gameplane.local/managed-by"
	LabelModuleName    = "gameplane.local/module-name"
	LabelModuleVersion = "gameplane.local/module-version"
	LabelModuleDigest  = "gameplane.local/module-digest"
	LabelModuleSource  = "gameplane.local/module-source"

	// ManagedByModule is the value of LabelManagedBy when a Module owns
	// a GameTemplate.
	ManagedByModule = "Module"
)

// LabelModuleChangelog marks a ConfigMap that holds release notes. Its value
// tells which: ChangelogOffered is the newest version of a source's catalog
// entry, ChangelogInstalled the bundle behind a GameTemplate.
const (
	LabelModuleChangelog = "gameplane.local/module-changelog"
	ChangelogOffered     = "offered"
	ChangelogInstalled   = "installed"
)

// Annotations on a GameServer for the notice about important release notes.
const (
	// AnnotationServerModuleVersion is the module version the server's
	// admitted template came from.
	AnnotationServerModuleVersion = "gameplane.local/module-version"
	// AnnotationServerModuleRevision is the content hash of the admitted
	// template that AnnotationServerModuleVersion was recorded for.
	AnnotationServerModuleRevision = "gameplane.local/module-version-revision"
	// AnnotationServerNotesSeen is the module version up to which the notes
	// are settled for the server.
	AnnotationServerNotesSeen = "gameplane.local/module-notes-seen"
)

// LabelModuleUpload marks a ConfigMap in the operator namespace as an
// uploaded module bundle (value "true"). upload-type ModuleSources
// index every ConfigMap carrying it; the bundle files live in the
// ConfigMap's data/binaryData under their canonical names
// (module.yaml, template.yaml, README.md, icon.png). `kubectl apply`
// of such a ConfigMap is equivalent to uploading through the
// dashboard.
const LabelModuleUpload = "gameplane.local/module-upload"

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=mod
// +kubebuilder:printcolumn:name="Source",type=string,JSONPath=`.spec.source.name`
// +kubebuilder:printcolumn:name="Module",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.status.appliedVersion`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:subresource:status

// Module is an installed instance of a Gameplane module bundle. The
// reconciler maintains a GameTemplate owned by this object.
type Module struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModuleSpec   `json:"spec,omitempty"`
	Status ModuleStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ModuleList is a list of Modules.
type ModuleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Module `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Module{}, &ModuleList{})
}
