package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// GameServerPhase is a high-level state for a GameServer, derived from
// the underlying StatefulSet/Pod + agent heartbeat.
// +kubebuilder:validation:Enum=Pending;Starting;Running;Stopping;Stopped;Suspended;Failed
type GameServerPhase string

// GameServerPhase constants define the possible values for a GameServer's phase.
const (
	GameServerPhasePending   GameServerPhase = "Pending"
	GameServerPhaseStarting  GameServerPhase = "Starting"
	GameServerPhaseRunning   GameServerPhase = "Running"
	GameServerPhaseStopping  GameServerPhase = "Stopping"
	GameServerPhaseStopped   GameServerPhase = "Stopped"
	GameServerPhaseSuspended GameServerPhase = "Suspended"
	GameServerPhaseFailed    GameServerPhase = "Failed"
)

// GameServer condition types.
const (
	// GameServerConditionAddressAssignment reports the outcome of a
	// spec.networking.addressPool / .address request: True once the address
	// manager has assigned the address, False while it is pending, was
	// ignored for the expose mode, or failed.
	GameServerConditionAddressAssignment = "AddressAssignment"

	// GameServerConditionDataWipe reports the outcome of the most recent
	// data-wipe request (spec via the wipe-data-requested annotation):
	// False with Reason "JobFailed" when the wipe Job could not empty the
	// volume (e.g. a permission error on a subdirectory it doesn't own).
	// Absent once a wipe has succeeded and been acked.
	GameServerConditionDataWipe = "DataWipe"

	// GameServerConditionSecurityAllowed reports whether spec.security may
	// start this server. False with Reason GameServerReasonRootOverrideDisallowed
	// while the cluster's "allow root overrides" setting is off and the
	// override is a root override (uid or gid 0, or use image default for a
	// run-as id). A stopped server is not started while False; a running one
	// is left untouched.
	GameServerConditionSecurityAllowed = "SecurityAllowed"

	// GameServerConditionPortAllocation reports the Service ports a server
	// holds in its template's port pool (operator --port-pool): True with
	// Reason "Allocated", or False with Reason "PoolExhausted" when the pool
	// has no free block, in which case the server has no Service. Absent
	// when the template draws from no pool.
	GameServerConditionPortAllocation = "PortAllocation"

	// GameServerConditionModpackReady reports the progress of the current
	// modpack change (spec.modpack): True once status.modpack.phase is
	// Applied; False with Reason BackingUp, Applying or BackupFailed
	// otherwise. Absent while the server has never had a managed modpack.
	GameServerConditionModpackReady = "ModpackReady"

	// GameServerConditionDNSPublished reports whether every DNS record this
	// server should have is published (spec 046): True with Reason
	// "Published" once each desired record is Published or Present; False with
	// Reason "Pending" or "NotPublished" otherwise. Absent when DNS is not
	// enabled in the cluster or the server has no records to publish.
	GameServerConditionDNSPublished = "DNSPublished"
)

// Modpack annotations on a GameServer.
const (
	// ModpackAdoptedAnnotation ("true") is set by the API's legacy sweep on a
	// server whose pre-spec.modpack pack was adopted into spec.modpack; the
	// operator keeps rendering the legacy env until the next pod start it
	// drives, then removes the annotation.
	ModpackAdoptedAnnotation = "gameplane.local/modpack-adopted"

	// ModpackRemoveAnnotation holds JSON {"requestId": string, "backupFirst":
	// bool}. Set by the API on Remove, cleared by the operator once applied;
	// kept with status.modpack.applied when the removal's backup fails so a
	// retry (new requestId) runs it again.
	ModpackRemoveAnnotation = "gameplane.local/modpack-remove"
)

// GameServer condition reasons for GameServerConditionSecurityAllowed.
const (
	// GameServerReasonRootOverrideDisallowed is the SecurityAllowed=False reason
	// used while the cluster does not allow root overrides.
	GameServerReasonRootOverrideDisallowed = "RootOverrideDisallowed"
)

// SecuritySource records where a resolved security setting came from.
// +kubebuilder:validation:Enum=ModuleDefault;Override;ImageDefaultOverride;ImageDefault;BuiltInDefault
type SecuritySource string

const (
	// SecuritySourceModuleDefault means the value is the GameTemplate's spec.security default.
	SecuritySourceModuleDefault SecuritySource = "ModuleDefault"

	// SecuritySourceOverride means the value is the GameServer's spec.security override.
	SecuritySourceOverride SecuritySource = "Override"

	// SecuritySourceImageDefaultOverride means the server overrides the setting with
	// "use image default", so no value is applied even if the module sets one.
	SecuritySourceImageDefaultOverride SecuritySource = "ImageDefaultOverride"

	// SecuritySourceImageDefault means nothing is applied and the image's own default is used.
	SecuritySourceImageDefault SecuritySource = "ImageDefault"

	// SecuritySourceBuiltInDefault means the value is the operator's built-in default
	// (used only for the volume ownership check).
	SecuritySourceBuiltInDefault SecuritySource = "BuiltInDefault"
)

// CustomVersionSelection is a typed game version and the loader to run it
// with (spec 050).
type CustomVersionSelection struct {
	// Version is the typed game version, e.g. "1.7.10".
	// +kubebuilder:validation:Pattern=`^[0-9a-z]([0-9a-z.-]*[0-9a-z])?$`
	// +kubebuilder:validation:MaxLength=32
	Version string `json:"version"`

	// Loader is one of the template's customVersion.loaders[].loader.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=40
	Loader string `json:"loader"`
}

// +kubebuilder:validation:XValidation:rule="!(has(self.version) && self.version != '' && has(self.customVersion))",message="choose a catalog version or a custom version, not both"

// GameServerSpec is the desired state of a single game server instance.
type GameServerSpec struct {
	// TemplateRef references a GameTemplate that provides defaults for
	// image, ports, probes, etc. Required. Immutable after creation: the
	// StatefulSet fields derived from a template (image, selector labels)
	// cannot be repointed at another template in place, so changing this
	// after create wedges the StatefulSet reconcile with only an operator
	// log to explain why (F-047). Delete and recreate the GameServer to
	// switch templates.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="templateRef is immutable; delete and recreate the GameServer to switch templates"
	TemplateRef GameTemplateRef `json:"templateRef"`

	// TemplateRollout controls adoption of changes to the shared GameTemplate.
	// Omitted preserves Automatic adoption. Per-server overrides remain live.
	// +optional
	TemplateRollout *TemplateRolloutSpec `json:"templateRollout,omitempty"`

	// Suspend, when true, scales the underlying StatefulSet to zero.
	// Data is preserved. Transitions the GameServer to Suspended.
	// +kubebuilder:default=false
	// +optional
	Suspend bool `json:"suspend,omitempty"`

	// StopGracePeriodSeconds bounds the soft-stop: when Suspend flips true
	// and the template declares a Lifecycle.Stop sequence, the operator runs
	// it over RCON and waits up to this long for the game to go not-ready
	// before scaling the StatefulSet to zero (it scales early once the game
	// has actually stopped). It has no effect when the template declares no
	// stop sequence. Defaults to 30s.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=600
	// +kubebuilder:default=30
	// +optional
	StopGracePeriodSeconds *int32 `json:"stopGracePeriodSeconds,omitempty"`

	// TerminationGracePeriodSeconds is how long Kubernetes waits after asking
	// the game container to stop (SIGTERM) before killing it (SIGKILL). It
	// covers every way the pod goes away, including node drains and
	// preemption, where no Lifecycle.Stop sequence runs. Overrides the
	// GameTemplate's value; when both are unset the Kubernetes default of
	// 30s applies. A change takes effect at the server's next start.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=600
	// +optional
	TerminationGracePeriodSeconds *int64 `json:"terminationGracePeriodSeconds,omitempty"`

	// Image, when set, overrides GameTemplate.Spec.Image (and any image
	// resolved from Version). Useful for pinning a specific build or
	// running a fork.
	// +optional
	Image string `json:"image,omitempty"`

	// Version selects a GameTemplate.spec.versions[].id, pinning that
	// entry's image and appending its env (and provisioning its per-loader
	// mod volume). When the template declares versions and this is set, it
	// must match a catalog id or the server fails. Empty selects the
	// template's default version (the entry with default=true, else the
	// first); when the template declares no versions, this is ignored and
	// the server runs spec.image or the template Image.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=40
	// +optional
	Version string `json:"version,omitempty"`

	// CustomVersion runs a typed game version through the template's
	// spec.customVersion rule instead of a catalog entry (spec 050). It is
	// never set together with Version.
	// +optional
	CustomVersion *CustomVersionSelection `json:"customVersion,omitempty"`

	// Env is appended to (and overrides) the template's env vars.
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`

	// Config holds wizard-driven values keyed by ConfigField.Name from
	// the referenced GameTemplate. The operator materializes these as
	// env vars or files per the template's ConfigSchema.
	// +kubebuilder:validation:MaxProperties=64
	// +kubebuilder:validation:XValidation:rule="self.all(k, self[k].size() <= 4096)",message="config values must be at most 4096 characters"
	// +optional
	Config map[string]string `json:"config,omitempty"`

	// Probes overrides the template's readiness/liveness/startup probes.
	// Each set probe replaces the corresponding template probe; unset
	// probes fall back to the template.
	// +optional
	Probes *GameProbesSpec `json:"probes,omitempty"`

	// Resources overrides compute resources from the template.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Storage overrides the template's storage layout.
	// +optional
	Storage *GameStorageSpec `json:"storage,omitempty"`

	// Networking controls how the game is exposed outside the cluster.
	// +optional
	Networking GameServerNetworking `json:"networking,omitempty"`

	// NodeSelector / Tolerations / Affinity are passed through to the
	// pod spec unchanged.
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, self[k].size() <= 253)",message="nodeSelector values must be at most 253 characters"
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`

	// BackupPolicy inlines a BackupSchedule for this server. When set,
	// the operator creates/maintains a BackupSchedule owned by this
	// GameServer. Remove to stop scheduled backups.
	// +optional
	BackupPolicy *InlineBackupPolicy `json:"backupPolicy,omitempty"`

	// ServiceAccountName, when set, overrides the SA the pod runs as.
	// By default the operator creates a per-GameServer ServiceAccount
	// (`<name>-agent`) whose only grant is patching this GameServer's
	// status — the agent sidecar's heartbeat needs it. Overriding with
	// an SA that lacks that grant disables heartbeats (the server then
	// never reports Running).
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`

	// Mods pins the mods this server loads, for games whose server downloads
	// its own mods by id (see GameTemplate capabilities.mods.idList). Ignored
	// by file-drop games.
	// +optional
	Mods *GameServerModsSpec `json:"mods,omitempty"`

	// Idle configures automatic sleep while nobody is playing. Opt-in.
	// +optional
	Idle *IdleSpec `json:"idle,omitempty"`

	// Capture configures optional packet-capture capability for this GameServer.
	// +optional
	Capture *CaptureConfiguration `json:"capture,omitempty"`

	// Security overrides the module's security defaults (GameTemplate
	// spec.security) for this GameServer. Absent means no override. Saving a
	// change never restarts a running server; it applies at the next start.
	// +optional
	Security *GameServerSecuritySpec `json:"security,omitempty"`

	// Modpack is the modpack this server runs. Absent means no pack. The
	// operator renders the pack's env from this field (it never lives in
	// spec.env) and applies changes through status.modpack. Remove deletes
	// this field and sets the gameplane.local/modpack-remove annotation.
	// +optional
	Modpack *GameServerModpackSpec `json:"modpack,omitempty"`
}

// GameServerSecuritySpec overrides the module security defaults for one GameServer.
type GameServerSecuritySpec struct {
	// RunAsUser overrides the uid the game container runs as.
	// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.useImageDefault)",message="security.runAsUser: set exactly one of value or useImageDefault"
	// +kubebuilder:validation:XValidation:rule="!has(self.useImageDefault) || self.useImageDefault == true",message="security.runAsUser.useImageDefault must be true when set"
	// +optional
	RunAsUser *SecurityIDOverride `json:"runAsUser,omitempty"`

	// RunAsGroup overrides the gid the game container runs as.
	// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.useImageDefault)",message="security.runAsGroup: set exactly one of value or useImageDefault"
	// +kubebuilder:validation:XValidation:rule="!has(self.useImageDefault) || self.useImageDefault == true",message="security.runAsGroup.useImageDefault must be true when set"
	// +optional
	RunAsGroup *SecurityIDOverride `json:"runAsGroup,omitempty"`

	// FSGroup overrides the gid the kubelet chowns the data volume to.
	// +kubebuilder:validation:XValidation:rule="has(self.value) != has(self.useImageDefault)",message="security.fsGroup: set exactly one of value or useImageDefault"
	// +kubebuilder:validation:XValidation:rule="!has(self.useImageDefault) || self.useImageDefault == true",message="security.fsGroup.useImageDefault must be true when set"
	// +optional
	FSGroup *SecurityIDOverride `json:"fsGroup,omitempty"`

	// VolumeOwnershipCheck overrides the module's ownership check policy.
	// Omitted means the module's value, else OnlyWhenWrong.
	// +kubebuilder:validation:Enum=EveryStart;OnlyWhenWrong
	// +optional
	VolumeOwnershipCheck VolumeOwnershipCheck `json:"volumeOwnershipCheck,omitempty"`
}

// SecurityIDOverride is a per-server override for a uid or gid. Exactly one of
// Value and UseImageDefault is set. UseImageDefault, when set, is always true.
type SecurityIDOverride struct {
	// Value is the uid or gid to apply.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=4294967295
	// +optional
	Value *int64 `json:"value,omitempty"`

	// UseImageDefault applies no value for this id, even if the module sets one.
	// +optional
	UseImageDefault *bool `json:"useImageDefault,omitempty"`
}

// ModpackRef identifies one modpack version from a registry.
type ModpackRef struct {
	// Provider names the registry (a provider of the template's registry
	// list that declares modpacks), e.g. "modrinth", "curseforge", "ftb".
	// The operator renders nothing for a provider the template does not
	// declare with modpacks.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^[a-z0-9-]+$`
	Provider string `json:"provider"`

	// Project is the pack's slug (Modrinth, CurseForge) or numeric id (FTB).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+$`
	Project string `json:"project"`

	// Version is the pinned pack version id. Empty only for adopted packs
	// whose installed version could not be read ("Not pinned").
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]*$`
	// +optional
	Version string `json:"version,omitempty"`

	// Title is the pack's display name; display only.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	Title string `json:"title,omitempty"`

	// VersionName is the version's display name; display only.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	VersionName string `json:"versionName,omitempty"`
}

// GameServerModpackSpec is the desired modpack for a server.
type GameServerModpackSpec struct {
	ModpackRef `json:",inline"`

	// BackupFirst asks for a backup before the change is applied. Honoured
	// only when the server has a backup destination.
	// +optional
	BackupFirst bool `json:"backupFirst,omitempty"`

	// RequestID is a fresh id the API sets on every install request, so a retry of the same choice (for example after BackupFailed) is a new change.
	// +optional
	RequestID string `json:"requestId,omitempty"`
}

// ModpackPhase is the progress of the current modpack change.
// +kubebuilder:validation:Enum=Pending;BackingUp;Applying;Applied;BackupFailed
type ModpackPhase string

// ModpackPhase constants.
const (
	ModpackPhasePending      ModpackPhase = "Pending"
	ModpackPhaseBackingUp    ModpackPhase = "BackingUp"
	ModpackPhaseApplying     ModpackPhase = "Applying"
	ModpackPhaseApplied      ModpackPhase = "Applied"
	ModpackPhaseBackupFailed ModpackPhase = "BackupFailed"
)

// GameServerModpackStatus is the observed state of spec.modpack.
type GameServerModpackStatus struct {
	// ObservedGeneration is the generation of the last change handled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Phase is the progress of the current change.
	// +optional
	Phase ModpackPhase `json:"phase,omitempty"`

	// Applied is the pack the pod renders now; nil when none.
	// +optional
	Applied *ModpackRef `json:"applied,omitempty"`

	// BackupName is the Backup created for this change.
	// +optional
	BackupName string `json:"backupName,omitempty"`

	// Message is a human-readable reason for BackupFailed.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Message string `json:"message,omitempty"`

	// Target is the spec.modpack the in-flight change (BackingUp or
	// BackupFailed) started from; nil for a removal. A change is superseded
	// when spec.modpack or the request id no longer match it, not when the
	// generation moves.
	// +optional
	Target *ModpackRef `json:"target,omitempty"`

	// RequestID is the install or removal request id the in-flight change
	// started from.
	// +optional
	RequestID string `json:"requestId,omitempty"`

	// KeyShared reports the game container currently gets a shared CurseForge
	// key from the server-owned Secret through the template's apiKeyEnv
	// (valueFrom.secretKeyRef).
	// +optional
	KeyShared bool `json:"keyShared,omitempty"`
}

// IdleSpec configures idle auto-sleep: the operator scales the server down
// once it has reported no online players for AfterMinutes, and brings it back
// on a WakeWindows cron tick or an explicit wake request.
//
// Sleeping reuses the same graceful path as spec.suspend — the module-declared
// stop sequence runs first, so the world is saved — and retains the data
// volume. It is deliberately *not* expressed as spec.suspend: that field is
// the user's own power switch, and conflating the two would let a wake window
// resurrect a server its owner had deliberately turned off.
//
// A server whose game reports no player count can never satisfy the trigger
// (unknown is not zero — see AgentStatus.PlayersOnline). Rather than sleeping
// forever without explanation, the controller records why on
// IdleStatus.Reason, which the dashboard surfaces on the server's Overview.
type IdleSpec struct {
	// Enabled turns idle auto-sleep on for this server.
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// AfterMinutes is how long the server must continuously report zero
	// online players before it is put to sleep. The floor of 5 minutes keeps
	// a server from flapping between the last player leaving and the next
	// arriving.
	// +kubebuilder:validation:Minimum=5
	// +kubebuilder:validation:Maximum=1440
	// +kubebuilder:default=30
	// +optional
	AfterMinutes *int32 `json:"afterMinutes,omitempty"`

	// WakeWindows are cron expressions, in the cluster's timezone, at which a
	// sleeping server is woken back up — the scheduled counterpart to the
	// dashboard's Wake button, so a server can be up before players arrive
	// without anyone holding write access.
	//
	// Same five-field form and structural guard as BackupScheduleSpec.Schedule;
	// the controller parses with robfig/cron/v3 and reports an unparseable
	// entry as a failed condition. A window never wakes a server the user
	// suspended by hand.
	//
	// Bounded (and each entry length-capped) deliberately: an unbounded list
	// carrying a per-item rule blows the apiserver's CEL cost budget and gets
	// the whole CRD rejected at install time.
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:MinLength=9
	// +kubebuilder:validation:items:MaxLength=64
	// +kubebuilder:validation:items:Pattern=`^\S+\s+\S+\s+\S+\s+\S+\s+\S+(\s+\S+)?$`
	// +listType=atomic
	// +optional
	WakeWindows []string `json:"wakeWindows,omitempty"`

	// WakeOnConnect arms the wake sentinel for this server: while it is
	// asleep, a small pod holds its advertised ports and wakes it when a
	// player genuinely tries to join, instead of the player getting a
	// connection error. Costs one small pod per sleeping server, so it is
	// opt-in; without it, waking needs a wakeWindows tick, the dashboard,
	// or POST /servers/{name}:wake.
	// +kubebuilder:default=false
	// +optional
	WakeOnConnect bool `json:"wakeOnConnect,omitempty"`
}

// CaptureConfiguration configures optional packet-capture capability for a GameServer.
// The opt-in Enabled flag controls whether the capture sidecar is injected as an ephemeral
// container; RetentionSeconds allows per-server override of the cluster-default retention window.
type CaptureConfiguration struct {
	// Enabled: opt-in flag for packet-capture capability on this GameServer.
	// If false or omitted, no capture sidecar is injected; the game container is unchanged.
	// In the legacy profile, the operator injects the capture sidecar via
	// pods/ephemeralcontainers, live, without restarting the game container.
	// Disabling (true→false) does not remove the sidecar from a running pod — Kubernetes
	// has no API to remove ephemeral containers — but stops accepting new captures.
	// Restricted workloads require NodeDiagnostic instead and never inject a sidecar.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Type=boolean
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// NodeDiagnostic permits the separately deployed node capture worker for
	// this server. Application administrators must explicitly opt in. The
	// worker has host-level capabilities; it never weakens the game Pod.
	// Required for capture on Restricted workloads. Off by default.
	// +optional
	NodeDiagnostic bool `json:"nodeDiagnostic,omitempty"`

	// RetentionSeconds: optional per-GameServer override of the cluster-default retention window
	// after a capture completes. Unit: seconds. If omitted, the cluster default
	// (Helm value capture.defaultRetentionSeconds) is used. Must not exceed the cluster
	// maximum (capture.maxRetentionSeconds); the API validates this at NetworkCapture creation.
	// The maximum of 604800 seconds (7 days) is a storage-limitation-informed default,
	// per GDPR Art. 5(1)(e), not a legal mandate — implementations may enforce different policies.
	// Examples: 86400 (24 hours), 2592000 (30 days).
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=604800
	// +optional
	RetentionSeconds *int32 `json:"retentionSeconds,omitempty"`
}

// GameServerModsSpec is the set of mods selected for a server whose game
// installs mods by id (see GameTemplate capabilities.mods.idList).
type GameServerModsSpec struct {
	// IDs are the provider-native mod ids, in order.
	// +kubebuilder:validation:MaxItems=200
	// +optional
	IDs []ModRef `json:"ids,omitempty"`
}

// ModRef is one provider-native mod id, optionally labeled for display.
type ModRef struct {
	// ID is the provider-native mod id (e.g. a CurseForge project id).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9._-]+$`
	ID string `json:"id"`
	// Name is a display label only. It is never projected into the game —
	// it exists so the dashboard can render the list without a registry
	// round-trip.
	// +kubebuilder:validation:MaxLength=128
	// +optional
	Name string `json:"name,omitempty"`
}

// GameTemplateRef identifies a GameTemplate by name.
type GameTemplateRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// GameServerNetworking controls service + ingress for the game.
type GameServerNetworking struct {
	// Expose controls the Service type fronting the game pod.
	// - "ClusterIP": reachable only from within the cluster (default)
	// - "NodePort": exposed on a high port on every node
	// - "LoadBalancer": request an external LB (cloud)
	// - "Hostport": advertise a specific host port via HostPort pod spec
	// +kubebuilder:validation:Enum=ClusterIP;NodePort;LoadBalancer;Hostport
	// +kubebuilder:default=ClusterIP
	// +optional
	Expose string `json:"expose,omitempty"`

	// Hostname is an optional DNS name the operator may advertise via
	// ingress / external-dns annotations on the Service. Must be an
	// RFC 1123 hostname: dotted labels of 1-63 alphanumeric characters
	// or hyphens, no leading/trailing hyphen, at most 253 characters
	// total. The operator does not create the DNS record itself.
	// NodePort servers advertise this name with the assigned node port.
	// LoadBalancer servers advertise it once the load balancer has an address.
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$`
	// +optional
	Hostname string `json:"hostname,omitempty"`

	// ServiceAnnotations are merged into the fronting Service's
	// annotations (useful for LoadBalancer-specific config, external-dns
	// hooks, etc.).
	// +kubebuilder:validation:MaxProperties=32
	// +kubebuilder:validation:XValidation:rule="self.all(k, self[k].size() <= 4096)",message="serviceAnnotations values must be at most 4096 characters"
	// +optional
	ServiceAnnotations map[string]string `json:"serviceAnnotations,omitempty"`

	// PortOverrides lets the user pin a specific NodePort or override
	// the Service port for a named template port.
	// +optional
	PortOverrides []PortOverride `json:"portOverrides,omitempty"`

	// LoadBalancerClass selects the load-balancer implementation for the
	// fronting Service (service.spec.loadBalancerClass), for a cluster that
	// runs more than one, or a custom one for game traffic. It only takes
	// effect when Expose=LoadBalancer. Kubernetes doesn't allow changing a
	// Service's class, so when this changes the operator replaces the
	// Service, which gets a new cluster IP and, usually, a new external
	// address. Unset leaves the Service's class as it is. The value is a
	// Kubernetes qualified name: an optional DNS-subdomain prefix and a
	// slash, then a name of at most 63 characters. The prefix is at most 253
	// characters, so the whole value is at most 317.
	// +kubebuilder:validation:MaxLength=317
	// +kubebuilder:validation:XValidation:rule="!self.contains('/') || self.split('/')[0].size() <= 253",message="the loadBalancerClass prefix must be at most 253 characters"
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`
	// +optional
	LoadBalancerClass *string `json:"loadBalancerClass,omitempty"`

	// SourceRanges is an IP allow-list (CIDRs) for the fronting Service. It
	// maps to service.spec.loadBalancerSourceRanges and therefore only takes
	// effect when Expose=LoadBalancer (cloud LBs that honor it); it is
	// ignored for ClusterIP/NodePort. Empty allows all clients.
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:XValidation:rule="self.all(c, c.contains('/'))",message="each sourceRange must be a CIDR, e.g. 203.0.113.0/24"
	// +listType=atomic
	// +optional
	SourceRanges []string `json:"sourceRanges,omitempty"`

	// AddressPool names the load-balancer address pool the operator should
	// request this server's external address from. It only takes effect when
	// Expose=LoadBalancer; other expose modes ignore it (and the operator
	// flags the ignored preference on the AddressAssignment condition). The
	// operator translates the name per the cluster's address-manager flavor —
	// a metallb.io/address-pool annotation for MetalLB, a
	// gameplane.local/lb-pool label for Cilium — so the same spec works on
	// either. The value is the address manager's own pool object name, so it
	// must be an RFC 1123 subdomain — dotted labels of 1-63 alphanumeric
	// characters or hyphens, no leading/trailing hyphen. A label-only pattern
	// would reject a legitimately named pool such as "pool.us-east" at
	// admission, with no operator-side escape hatch. MaxLength 63 is the real
	// bound; the pattern only constrains the shape.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$`
	// +optional
	AddressPool string `json:"addressPool,omitempty"`

	// Address requests one specific external address for this server. Like
	// AddressPool it only takes effect when Expose=LoadBalancer. When both
	// are set, Address wins for the assignment itself: the operator asks the
	// address manager for exactly this address and reports a failure rather
	// than silently falling back to any address in the pool.
	//
	// The format is deliberately not validated here: no CEL rule and no
	// Pattern, because unbounded CEL on this CRD has been rejected by the
	// apiserver on its cost budget. The operator parses the value during
	// reconciliation and reports a bad one through the AddressAssignment
	// condition instead. MaxLength 45 is the longest textual IPv6 form
	// (an IPv4-mapped address with a zone id).
	// +kubebuilder:validation:MaxLength=45
	// +optional
	Address string `json:"address,omitempty"`

	// Tunnel routes players through a relay instead of relying on cluster
	// ingress, for installs with no public IP and no ability to port-forward.
	// It layers over the backing Service rather than replacing it, so it
	// composes with idle auto-sleep and wake-on-connect.
	// +optional
	Tunnel *GameServerTunnel `json:"tunnel,omitempty"`

	// DNS controls the DNS records Gameplane publishes for this server
	// (spec 046). Records are only published when a DNSZone matches the
	// effective hostname and the cluster runs the DNS hub.
	// +optional
	DNS *GameServerDNS `json:"dns,omitempty"`
}

// GameServerDNS controls DNS publication for one GameServer.
type GameServerDNS struct {
	// Publish controls whether Gameplane writes this server's records. Nil
	// means true.
	// +kubebuilder:default=true
	// +optional
	Publish *bool `json:"publish,omitempty"`

	// PublicMappings gives the public address and port of a template port
	// when a router or edge forwards traffic to the server. A mapping wins
	// over the address the operator would otherwise derive for that port.
	// At most one mapping per port.
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=port
	// +optional
	PublicMappings []DNSPublicMapping `json:"publicMappings,omitempty"`
}

// DNSPublicMapping maps one template port to a public address and port.
type DNSPublicMapping struct {
	// Port is the name of a template port (spec.ports[].name).
	// +kubebuilder:validation:MinLength=1
	Port string `json:"port"`
	// Address is the public IP address or host name forwarded to the server.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Address string `json:"address"`
	// PublicPort is the public port forwarded to the server.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	PublicPort int32 `json:"publicPort"`
}

// PortOverride pins or remaps one of the template's declared ports.
type PortOverride struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// ServicePort overrides the external Service port.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	ServicePort int32 `json:"servicePort,omitempty"`

	// NodePort pins the NodePort when Networking.Expose is NodePort.
	// +kubebuilder:validation:Minimum=30000
	// +kubebuilder:validation:Maximum=32767
	// +optional
	NodePort int32 `json:"nodePort,omitempty"`
}

// GameServerTunnel configures relay-based connectivity for a server.
// +kubebuilder:validation:XValidation:rule="!self.enabled || has(self.credentialsSecretRef)",message="credentialsSecretRef is required when tunnel is enabled"
// +kubebuilder:validation:XValidation:rule="!self.enabled || self.provider != 'frp' || has(self.frp)",message="frp config is required when provider is frp"
type GameServerTunnel struct {
	// Enabled turns the tunnel on for this server.
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Provider selects which tunnel backend to use.
	// +kubebuilder:validation:Enum=frp;tailscale;playit
	Provider string `json:"provider"`

	// CredentialsSecretRef references a Secret in the GameServer's
	// namespace containing provider-specific credentials. The Secret's key
	// shape is documented in docs/tunnels.md per provider.
	// +optional
	CredentialsSecretRef *SecretNameRef `json:"credentialsSecretRef,omitempty"`

	// Frp configures an frp relay tunnel (static public address).
	// +optional
	Frp *FrpTunnelSpec `json:"frp,omitempty"`

	// Tailscale configures a Tailscale tunnel (private tailnet only).
	// +optional
	Tailscale *TailscaleTunnelSpec `json:"tailscale,omitempty"`

	// Playit configures a Playit tunnel (dynamic public address).
	// +optional
	Playit *PlayitTunnelSpec `json:"playit,omitempty"`
}

// FrpTunnelSpec configures frp relay tunnel settings.
type FrpTunnelSpec struct {
	// ServerAddr is the hostname or IP of the frps server.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?\.?$|^((25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)$|^(([0-9a-fA-F]{1,4}:){7}[0-9a-fA-F]{1,4}|([0-9a-fA-F]{1,4}:){1,7}:|([0-9a-fA-F]{1,4}:){1,6}:[0-9a-fA-F]{1,4}|([0-9a-fA-F]{1,4}:){1,5}(:[0-9a-fA-F]{1,4}){1,2}|([0-9a-fA-F]{1,4}:){1,4}(:[0-9a-fA-F]{1,4}){1,3}|([0-9a-fA-F]{1,4}:){1,3}(:[0-9a-fA-F]{1,4}){1,4}|([0-9a-fA-F]{1,4}:){1,2}(:[0-9a-fA-F]{1,4}){1,5}|[0-9a-fA-F]{1,4}:(:[0-9a-fA-F]{1,4}){1,6}|:((:[0-9a-fA-F]{1,4}){1,7}|:)|([0-9a-fA-F]{1,4}:){6}((25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)|([0-9a-fA-F]{1,4}:){1,5}:((25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)|::([0-9a-fA-F]{1,4}:){0,5}((25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}(25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?))$`
	ServerAddr string `json:"serverAddr"`

	// ServerPort is the frps listening port.
	// +kubebuilder:default=7000
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	ServerPort int32 `json:"serverPort,omitempty"`

	// CACertificate is the PEM certificate of the CA that signed the frps
	// server's certificate, or that certificate itself when it is self-signed.
	// When set, the tunnel connects only to a server whose certificate is
	// signed by it and names serverAddr. When unset, the connection is
	// encrypted but the server's identity is not checked. Several certificates
	// may be concatenated. Never put the private key here.
	// +kubebuilder:validation:MaxLength=16384
	// +kubebuilder:validation:XValidation:rule="self.contains('-----BEGIN CERTIFICATE-----') && !self.contains('PRIVATE KEY')",message="caCertificate must hold PEM certificates only, without a private key"
	// +optional
	CACertificate string `json:"caCertificate,omitempty"`

	// RemotePorts maps advertised template ports to ports on the frps host.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	RemotePorts []RemotePortMapping `json:"remotePorts"`
}

// RemotePortMapping associates a template port name with its remote port.
type RemotePortMapping struct {
	// Name is the advertised port name from the GameTemplate.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`
	Name string `json:"name"`

	// RemotePort is the port on the frps host.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	RemotePort int32 `json:"remotePort"`
}

// TailscaleTunnelSpec configures Tailscale tunnel settings.
type TailscaleTunnelSpec struct {
	// Hostname is the MagicDNS device name. If empty, defaults to the
	// GameServer name. Must be an RFC 1123 label: 1-63 alphanumeric
	// characters or hyphens, no leading/trailing hyphen.
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)?$`
	// +optional
	Hostname string `json:"hostname,omitempty"`

	// Tags are Tailscale ACL tags requested for the device when it
	// registers through embedded tsnet. Each entry is "tag:<name>" or a
	// bare name, which gets the "tag:" prefix. The tailnet policy must grant
	// tagOwners to the auth key's owner. Invalid or refused tags keep the
	// tunnel not ready; it never silently registers without requested tags.
	// Changing tags replaces the Pod and requires a reusable auth key.
	// See tunnel/specs.md for identity persistence and registration details.
	// +kubebuilder:validation:MaxItems=8
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// PlayitTunnelSpec configures Playit tunnel settings.
// The assigned public address is reported into status.endpoints by the
// tunnel pod, not configured here.
type PlayitTunnelSpec struct {
	// TunnelName is an optional label used when creating the tunnel via
	// the Playit API.
	// +kubebuilder:validation:MaxLength=63
	// +optional
	TunnelName string `json:"tunnelName,omitempty"`
}

// InlineBackupPolicy is the subset of BackupScheduleSpec a user can
// configure when enabling backups directly from GameServer. The
// operator materializes this into a managed BackupSchedule.
type InlineBackupPolicy struct {
	// +kubebuilder:validation:Enum=preserve;stop-copy-restart
	// +optional
	PowerPolicy string `json:"powerPolicy,omitempty"`
	// +kubebuilder:validation:Enum=primary-only;all-data
	// +optional
	VolumePolicy string `json:"volumePolicy,omitempty"`

	// Schedule is a standard cron expression; same structural guard as
	// BackupScheduleSpec.Schedule so typos are rejected at admission
	// instead of failing inside the reconcile loop of the materialized
	// BackupSchedule.
	// +kubebuilder:validation:MinLength=9
	// +kubebuilder:validation:Pattern=`^\S+\s+\S+\s+\S+\s+\S+\s+\S+(\s+\S+)?$`
	Schedule string `json:"schedule"`

	// RepoRef points at a BackupRepo (cluster-scoped resource, TBD) or
	// inline secret with restic repo + credentials.
	RepoRef SecretKeySelector `json:"repoRef"`

	// +optional
	Retention *BackupRetention `json:"retention,omitempty"`

	// +optional
	Suspend bool `json:"suspend,omitempty"`
}

// TemplateRolloutSpec controls when installed template content is adopted.
type TemplateRolloutSpec struct {
	// Policy defaults to Automatic. OnRequest requires the exact desired digest.
	// +kubebuilder:validation:Enum=Automatic;OnRequest
	// +kubebuilder:default=Automatic
	// +optional
	Policy string `json:"policy,omitempty"`
	// RequestedRevision authorizes this SHA256 only, never future revisions.
	// Read status.templateRevision.desired and copy it here to admit an update.
	// Initial provisioning always adopts the installed template.
	// +kubebuilder:validation:Pattern=`^[a-f0-9]{64}$`
	// +optional
	RequestedRevision string `json:"requestedRevision,omitempty"`
}

// TemplateRevisionStatus distinguishes installed, admitted and observed content.
type TemplateRevisionStatus struct {
	// Desired is the installed template's SHA256; empty if it is unavailable.
	// +optional
	Desired string `json:"desired,omitempty"`
	// Effective is the immutable content used for all derived resources.
	// +optional
	Effective string `json:"effective,omitempty"`
	// Running comes from an owned Pod with a running game container. Empty
	// means no running revision is known, including pre-upgrade legacy Pods.
	// +optional
	Running string `json:"running,omitempty"`
}

// ObservedGameImage retains the last game process's image after its Pod is removed.
type ObservedGameImage struct {
	WorkloadUID string `json:"workloadUID"`
	PodUID      string `json:"podUID"`
	ClaimUID    string `json:"claimUID"`
	Image       string `json:"image"`
	ImageID     string `json:"imageID"`
	// DataRevision identifies the last in-place restore or wipe before this game ran.
	// +optional
	DataRevision string `json:"dataRevision,omitempty"`
}

// GameServerStatus is the observed state of a GameServer.
type GameServerStatus struct {
	// LastGameImage binds the last observed writer to its workload and primary claim.
	// +optional
	LastGameImage *ObservedGameImage `json:"lastGameImage,omitempty"`
	// TemplateRevision is a read model; operator-owned annotations and immutable
	// ConfigMaps retain admission state across status resets and leader changes.
	// +optional
	TemplateRevision *TemplateRevisionStatus `json:"templateRevision,omitempty"`
	// +optional
	Phase GameServerPhase `json:"phase,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// StorageClassName is the StorageClass of the server's data volume, read
	// from the volume claim itself. Empty until the claim exists.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`

	// Conditions carry detailed state transitions. Standard Ready,
	// Progressing, and Healthy conditions are surfaced in the UI.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// ConditionArgs carries, per condition Type, the values interpolated into
	// that condition's English message, so clients can render the localized
	// message for the condition's current Reason (translation id
	// condition.<type>.<reason>, lower-cased). The English Message is
	// unchanged and stays the fallback. An entry exists only while the
	// condition's current Reason has arguments; it is removed when the Reason
	// changes to one without.
	// +optional
	ConditionArgs map[string]map[string]string `json:"conditionArgs,omitempty"`

	// Endpoints lists the externally reachable addresses advertised for
	// this server (populated once the Service is reconciled).
	// +optional
	Endpoints []GameServerEndpoint `json:"endpoints,omitempty"`

	// Agent reports runtime info sourced from the in-pod agent sidecar.
	// +optional
	Agent *AgentStatus `json:"agent,omitempty"`

	// StartedAt is the wall-clock time the game container was last
	// observed as Ready.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// LastBackupTime is the completion time of the most recent
	// successful backup of this server.
	// +optional
	LastBackupTime *metav1.Time `json:"lastBackupTime,omitempty"`

	// Idle reports the observed state of idle auto-sleep (spec.idle).
	// +optional
	Idle *IdleStatus `json:"idle,omitempty"`

	// Capture reports the observed state of the capture system for this GameServer.
	// +optional
	Capture *CaptureStatus `json:"capture,omitempty"`

	// Security reports the desired and last-applied security settings for this
	// GameServer. Written only by the reconciler, as a merge patch of this field.
	// +optional
	Security *GameServerSecurityStatus `json:"security,omitempty"`

	// TunnelEndpoints are the per-port addresses reported by the tunnel pod.
	// For frp/tailscale these are computed from the spec at reconcile time;
	// for playit they arrive asynchronously as the pod discovers assignments.
	// This field is read-only; only the tunnel pod (via its per-server
	// ServiceAccount) may patch it.
	// +kubebuilder:validation:MaxItems=32
	// +optional
	TunnelEndpoints []GameServerEndpoint `json:"tunnelEndpoints,omitempty"`

	// Modpack reports the progress and result of spec.modpack changes.
	// Missing-download files are not stored here; the API reads them live.
	// +optional
	Modpack *GameServerModpackStatus `json:"modpack,omitempty"`

	// DNS reports the published DNS records of this server (spec 046).
	// +optional
	DNS *GameServerDNSStatus `json:"dns,omitempty"`
}

// GameServerDNSStatus is the observed DNS publication state of a GameServer.
type GameServerDNSStatus struct {
	// Reason explains why nothing (or not everything) is published.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Reason string `json:"reason,omitempty"`
	// Records mirrors the owning DNSRecordSet's per-record status.
	// +optional
	Records []DNSRecordStatus `json:"records,omitempty"`
}

// GameServerSecurityStatus is the reconciler's read model of spec.security.
type GameServerSecurityStatus struct {
	// Desired is what the next start will use: the server override over the
	// module default over nothing. Set after the first reconcile.
	// +optional
	Desired *SecuritySettings `json:"desired,omitempty"`

	// Applied is what the pod last started with, read from the StatefulSet
	// annotation written once a pod's volumes were set up. Omitted before the
	// first start.
	// +optional
	Applied *SecuritySettings `json:"applied,omitempty"`

	// Pending is true when Applied exists and any value differs from Desired.
	// A change of source with the same value is not pending.
	// +optional
	Pending bool `json:"pending,omitempty"`
}

// SecuritySettings is one full set of resolved security settings.
type SecuritySettings struct {
	// RunAsUser is the resolved game container uid.
	RunAsUser SecurityIDStatus `json:"runAsUser"`

	// RunAsGroup is the resolved game container gid.
	RunAsGroup SecurityIDStatus `json:"runAsGroup"`

	// FSGroup is the resolved volume filesystem group.
	FSGroup SecurityIDStatus `json:"fsGroup"`

	// VolumeOwnershipCheck is the resolved ownership check policy.
	VolumeOwnershipCheck SecurityCheckStatus `json:"volumeOwnershipCheck"`
}

// SecurityIDStatus is a resolved uid or gid and where it came from.
type SecurityIDStatus struct {
	// Value is the applied id. Absent when no id is applied (image default).
	// +optional
	Value *int64 `json:"value,omitempty"`

	// Source records where the value came from.
	// +kubebuilder:validation:Required
	Source SecuritySource `json:"source"`
}

// SecurityCheckStatus is a resolved volume ownership check policy and its source.
type SecurityCheckStatus struct {
	// Value is EveryStart or OnlyWhenWrong.
	// +kubebuilder:validation:Enum=EveryStart;OnlyWhenWrong
	// +kubebuilder:validation:Required
	Value VolumeOwnershipCheck `json:"value"`

	// Source records where the value came from.
	// +kubebuilder:validation:Required
	Source SecuritySource `json:"source"`
}

// IdleStatus is the observed state of idle auto-sleep. It is a read model:
// the authoritative sleep marker is an operator-owned annotation, so the
// decision survives a status subresource being reset.
type IdleStatus struct {
	// EmptySince is when the server first reported a *fresh* zero player
	// count. It is cleared the moment a player appears or the count goes
	// unknown, so the elapsed time since it is the true continuous-empty
	// duration. Nil while the server is not accumulating idle time.
	// +optional
	EmptySince *metav1.Time `json:"emptySince,omitempty"`

	// Asleep reports whether the operator has scaled this server down for
	// idleness. While true the phase reads Suspended with reason IdleAsleep;
	// it is distinct from spec.suspend, which is the user's own stop.
	// +optional
	Asleep bool `json:"asleep,omitempty"`

	// AsleepSince is when the server was put to sleep.
	// +optional
	AsleepSince *metav1.Time `json:"asleepSince,omitempty"`

	// LastWakeTime is when it was last woken, by a wake window or an
	// explicit request.
	// +optional
	LastWakeTime *metav1.Time `json:"lastWakeTime,omitempty"`

	// Reason explains the current idle state in one short phrase — why the
	// server is not accumulating idle time, or what woke it.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	Reason string `json:"reason,omitempty"`
}

// CaptureStatus is the observed state of the capture system for one GameServer.
// It tracks capture readiness, the currently active capture (if any), and metadata about
// recent capture activity.
type CaptureStatus struct {
	// Ready: whether the capture sidecar is currently running and able to accept new capture requests.
	// True only while the ephemeral container is Running and listening on its capture port.
	// False if the sidecar has not been injected, has crashed, or spec.capture.enabled is false.
	// +optional
	Ready bool `json:"ready,omitempty"`

	// ActiveCapture: name of the NetworkCapture currently in Pending or Running phase for this GameServer, if any.
	// Cleared (set to nil) when that capture transitions to Completed, Failed, or Expired.
	// Allows finding the in-progress capture without listing all NetworkCaptures in the namespace.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:MaxLength=255
	// +optional
	ActiveCapture *string `json:"activeCapture,omitempty"`

	// LastCaptureTime: timestamp of the most recent capture reaching a terminal phase
	// (Completed or Failed) on this GameServer. Not updated for Pending/Running/Expired transitions.
	// +optional
	LastCaptureTime *metav1.Time `json:"lastCaptureTime,omitempty"`

	// SidecarRestarts: count of container restarts observed for the capture ephemeral container.
	// NOTE: ephemeral containers cannot be restarted by Kubernetes (RestartPolicy does not apply).
	// This field is expected to stay 0 in practice but is retained to surface any unexpected
	// restarts (e.g. via node-level mechanisms) and as a stable field name if the implementation
	// later adds a genuinely restartable variant.
	// +optional
	SidecarRestarts int32 `json:"sidecarRestarts,omitempty"`
}

// GameServerEndpoint is a single externally reachable (host, port)
// associated with a named template port.
type GameServerEndpoint struct {
	Name string `json:"name"`
	// Host is the connection hostname or IP. For NodePort it is the game
	// hostname or a serving node's external IP, or empty while neither is known.
	Host string `json:"host"`
	Port int32  `json:"port"`

	// ServiceAddress is the address the backing Service was assigned (its
	// load-balancer IP or hostname, or its cluster IP while none is
	// published), kept apart from Host so an advertised hostname doesn't
	// hide which address a server holds. Reconciler-owned; empty on tunnel
	// endpoints and on status written by an operator that predates it.
	// +optional
	ServiceAddress string `json:"serviceAddress,omitempty"`
	// +optional
	Protocol corev1.Protocol `json:"protocol,omitempty"`

	// Private indicates the endpoint is reachable only from a private mesh
	// (e.g. Tailscale), not the public internet. The dashboard must label
	// it accordingly.
	// +optional
	Private bool `json:"private,omitempty"`

	// TunnelProvider is set when this endpoint is served by a tunnel
	// provider (frp, tailscale, playit) rather than the backing Service.
	// +optional
	TunnelProvider string `json:"tunnelProvider,omitempty"`

	// Pool is the load-balancer address pool this endpoint's address was
	// requested from. It is reconciler-owned — users express the preference
	// through spec.networking.addressPool, never here — and is empty when no
	// pool was requested or the cluster has no address manager configured.
	// +optional
	Pool string `json:"pool,omitempty"`
}

// AgentStatus is runtime state the sidecar reports via status updates.
type AgentStatus struct {
	// +optional
	Version string `json:"version,omitempty"`

	// +optional
	LastHeartbeat *metav1.Time `json:"lastHeartbeat,omitempty"`

	// PlayerQuery identifies the latest successful module-declared A2S or
	// RCON player-list query. An unsuccessful query clears the observation.
	// +optional
	PlayerQuery *PlayerQueryObservation `json:"playerQuery,omitempty"`

	// PlayersOnline is the count reported by the game protocol (RCON /
	// server query). Null (absent) means "unknown" — the game exposes no
	// player source, or the query failed. Consumers must not treat unknown
	// as zero: idle auto-sleep depends on exactly that distinction, and the
	// dashboard sums this field across servers, which is why the agent
	// patches null rather than a -1 sentinel (see
	// agent/internal/heartbeat.sendOnce).
	// +optional
	PlayersOnline *int32 `json:"playersOnline,omitempty"`

	// PlayersMax is the configured max player count, if known.
	// +optional
	PlayersMax *int32 `json:"playersMax,omitempty"`

	// GameVersion is the version string the running game reports.
	// +optional
	GameVersion string `json:"gameVersion,omitempty"`

	// CPUMillicores is the agent's own cgroup CPU usage averaged over the
	// last heartbeat interval, in millicores. nil means "unknown".
	// +optional
	CPUMillicores *int64 `json:"cpuMillicores,omitempty"`

	// CPULimitMillicores is the pod's cgroup CPU limit in millicores, or
	// nil when unlimited / unknown.
	// +optional
	CPULimitMillicores *int64 `json:"cpuLimitMillicores,omitempty"`

	// MemoryBytes is the pod's current cgroup memory usage in bytes. nil
	// means "unknown".
	// +optional
	MemoryBytes *int64 `json:"memoryBytes,omitempty"`

	// MemoryLimitBytes is the pod's cgroup memory limit in bytes, or nil
	// when unlimited / unknown.
	// +optional
	MemoryLimitBytes *int64 `json:"memoryLimitBytes,omitempty"`

	// DiskUsedBytes is observed usage scoped to the game data directory.
	// Older agents report usage across the entire filesystem. Templates that
	// pin spec.agent.image must adopt an updated agent for directory-scoped readings.
	// nil means "unknown".
	// +optional
	DiskUsedBytes *int64 `json:"diskUsedBytes,omitempty"`

	// DiskTotalBytes is the observed capacity scoped to the game data volume.
	// Older agents report the capacity of the entire filesystem.
	// nil means "unknown".
	// +optional
	DiskTotalBytes *int64 `json:"diskTotalBytes,omitempty"`
}

// PlayerQueryObservation ties a native query to the Pod that answered it.
type PlayerQueryObservation struct {
	// PodUID identifies the reporting game Pod across ordinal-zero replacements.
	PodUID string `json:"podUID"`
	// ObservedAt is when the query began, so a slow reply cannot qualify a
	// game container that restarted while the request was in flight.
	ObservedAt metav1.Time `json:"observedAt"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:shortName=gs
// +kubebuilder:printcolumn:name="Template",type=string,JSONPath=`.spec.templateRef.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Players",type=integer,JSONPath=`.status.agent.playersOnline`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// Asleep distinguishes an idle auto-sleep from a user's own stop, which the
// reused Suspended phase cannot. priority=1 keeps it out of the default table
// (it only shows under `-o wide`) so existing `kubectl get gs` output is
// unchanged.
// +kubebuilder:printcolumn:name="Asleep",type=boolean,JSONPath=`.status.idle.asleep`,priority=1
// +kubebuilder:subresource:status

// GameServer is a single running game server instance.
type GameServer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GameServerSpec   `json:"spec,omitempty"`
	Status GameServerStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// GameServerList is a list of GameServers.
type GameServerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GameServer `json:"items"`
}

func init() {
	SchemeBuilder.Register(&GameServer{}, &GameServerList{})
}
