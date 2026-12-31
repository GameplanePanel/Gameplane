// Minimal TypeScript surface mirroring the Gameplane CRDs. Kept lean —
// we use `unknown` for nested structures the UI doesn't yet render.

export interface ObjectMeta {
  name: string;
  uid?: string;
  namespace?: string;
  creationTimestamp?: string;
  // Bumped by the API server on every spec change; upload restores echo it when confirming.
  generation?: number;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
}

// A single user-supplied input for a declared server action.
export interface ActionParamDecl {
  name: string;
  displayName?: string;
  description?: string;
  type: "string" | "int" | "bool" | "enum";
  default?: string;
  enum?: string[];
  required?: boolean;
  // Status metric id whose live value pre-fills this param in the dialog.
  currentFrom?: string;
}

// A module-declared operator action surfaced as a button on the server
// detail page (spec.capabilities.actions[]). `command` is the agent's
// concern; the UI renders displayName/params and POSTs id+params.
export interface ServerActionDecl {
  id: string;
  displayName: string;
  description?: string;
  icon?: string;
  command?: string;
  params?: ActionParamDecl[];
  confirm?: boolean;
  danger?: boolean;
  commands?: string[];
  /** Canonical effect of an approved named action from the effective server template. */
  moderation?: "kick" | "ban" | "unban";
  /** The server authorized this installed action through full console access. */
  consoleShortcut?: boolean;
  transport?: "rcon" | "stdin";
  group?: string;
}

// A module-declared live metric (spec.capabilities.status.metrics[]).
export interface StatusMetricDecl {
  id: string;
  displayName: string;
  command?: string;
  regex?: string;
  unit?: string;
  performance?: {
    signal: "tick_rate" | "tick_duration" | "frame_rate";
    unit: "per_second" | "seconds" | "milliseconds";
    degradedThreshold?: string;
  };
}

// Install policy for the mods capability (spec.capabilities.mods.install).
export interface ModInstallPolicy {
  allowedHosts: string[];
  maxSizeMB?: number;
}

// spec.capabilities.mods.loaders[<loader>] — the mods directory for one
// loader/server-type, selected by the active version's loader.
export interface ModLoaderDecl {
  path: string;
  displayName?: string;
  extensions?: string[];
}

// spec.capabilities.mods.registry — selects a built-in external mod
// registry the dashboard can browse/search. When present (and the server's
// game supports it) the Mods tab offers a "Search registry" mode; absent
// means install-by-URL only.
export interface ModRegistryDecl {
  providers: ModProviderDecl[];
  credentialsSecretRef?: { name: string };
}

// The closed set of built-in registry engines (mirrors ModProvider.Provider's
// +kubebuilder:validation:Enum server-side). curseforge, steam, and nexus
// need an admin-configured API key and stay hidden from the Mods browser
// until one is set (see RegistryProviderInfo.available); the rest are keyless.
export type ModRegistryProvider =
  | "modrinth"
  | "thunderstore"
  | "curseforge"
  | "hangar"
  | "factorio"
  | "ftb"
  | "steam"
  | "spigot"
  | "github"
  | "umod"
  | "nexus";

// One declared registry provider on a template.
export interface ModProviderDecl {
  provider: ModRegistryProvider;
  credentialsSecretRef?: { name: string };
  modpacksOnly?: boolean;
  community?: string;
  // Required (>0) when provider is "steam" — facets Workshop browse/search
  // to this Steam app id. Ignored otherwise.
  steamAppID?: number;
  // Required (>0) when provider is "curseforge" — the numeric CurseForge
  // game this provider searches (e.g. 432 for Minecraft, 83374 for ARK:
  // Survival Ascended). Ignored otherwise.
  curseforgeGameID?: number;
  // Required when provider is "github" — the one repository whose Releases
  // stand in for versions. Ignored otherwise.
  github?: { owner: string; repo: string };
  modpacks?: ModpackDecl;
}

// registry.providers[].modpacks — enables the Modpacks tab for that
// provider. refEnv set = env-mode install (e.g. Minecraft/itzg
// MODRINTH_MODPACK); empty = deps-mode (resolve + install the pack's deps).
export interface ModpackDecl {
  // Effective-template responses disclose the workflow without exposing environment variables.
  mode?: "env" | "deps";
  refEnv?: string;
  versionEnv?: string;
  apiKeyEnv?: string;
  env?: { name: string; value?: string }[];
}

// GET /servers/{name}/mods/registry/providers — drives the provider switch.
export interface RegistryProviderInfo {
  provider: string;
  available: boolean;
  modpacks: boolean;
  modsBrowse?: boolean; // false => hide from Mods tab; undefined treated as true (old fixtures)
  modpacksBlockedReason?: string; // "curseforge_key_not_shared" => hide from Modpacks switch
}

export type ModpackPhase = "" | "Pending" | "BackingUp" | "Applying" | "Applied" | "BackupFailed";

export interface ModpackActive {
  provider: string;
  project: string;
  version: string;
  title: string;
  versionName: string;
  pinned: boolean;
  pendingRemoval?: boolean;
}

export interface ModpackMissingFile {
  mod: string;
  versionName: string;
  filename: string;
  downloadPage: string;
}

export interface ModpackView {
  active: ModpackActive | null;
  phase: ModpackPhase;
  message: string;
  backupName: string;
  keyShared: boolean;
  missingFiles: ModpackMissingFile[];
  missingFilesUnknown: boolean;
  downloadsPath: string;
  backupAvailable: boolean;
  // Name of the backup destination the pre-change backup uses; absent when none.
  backupDestination?: string;
  backupDestinationUid?: string;
}

export interface ModpackInstallBody {
  provider: string;
  project: string;
  version: string;
  title?: string;
  versionName?: string;
  backupFirst?: boolean;
  // Template version id the server should run after the install, set only
  // when the picked pack version needs a different server version.
  serverVersion?: string;
  // Custom version the server should run after the install (spec 050),
  // never together with serverVersion.
  customVersion?: CustomVersionSelection;
}

export interface CurseForgeShare {
  share: boolean;
  managedKey: boolean;
  // Where the effective CurseForge key comes from; "" when there is none.
  keySource?: "admin" | "startup-flag" | "";
}

// spec.capabilities.mods.idList — declares that this game's server
// downloads its own mods given a list of provider-native ids (ARK:
// Survival Ascended's CurseForge ids appended to its launch string,
// Project Zomboid's semicolon-separated MOD_IDS, generic Steam Workshop id
// lists) rather than the agent dropping files into a mods directory. Its
// presence on a template is the dashboard's signal to render the
// id-managed mods editor instead of the file-based install/list UI.
// The dashboard uses env, format and mode to protect custom configuration
// fields shared with the operator's projection of the mod list.
export interface ModIDListDecl {
  env: string;
  separator?: string;
  format?: string;
  mode?: "replace" | "append";
}

// spec.capabilities.mods — declares the mod directory and (optionally)
// the URL-install policy. A template uses either a single `path` (legacy)
// or a per-loader `loaders` map keyed by GameVersion.loader; install is
// offered only when `install` is set; `registry` enables in-app browse.
// `idList` is mutually exclusive with path/loaders in practice — see
// ModIDListDecl.
export interface ModsCapability {
  // Server-only hint for choosing the right mod directory when the current
  // version is hidden. An empty string means no active loader.
  activeLoader?: string;
  path?: string;
  loaders?: Record<string, ModLoaderDecl>;
  extensions?: string[];
  install?: ModInstallPolicy;
  registry?: ModRegistryDecl;
  idList?: ModIDListDecl;
}

// One provider-native mod id + display label — GameServer.spec.mods.ids,
// GET/PUT /servers/{name}/mods/ids. Mirrors api/internal/handlers/
// mod_ids.go's ModID DTO (and operator/api/v1alpha1/gameserver_types.go's
// ModRef). `name` is a display label only, never projected into the game.
export interface ModID {
  id: string;
  name?: string;
}

// spec.capabilities — only the surfaces the dashboard renders are typed;
// players/quiesce are agent-side and left opaque here.
export interface GameCapabilities {
  players?: unknown;
  backupFlush?: 'minecraft-save-all';
  quiesce?: unknown;
  actions?: ServerActionDecl[];
  status?: { metrics?: StatusMetricDecl[] };
  mods?: ModsCapability;
}

// Registry identity of an installed mod, recorded in the agent's install
// manifest at install time and echoed back in listings. provider "upload"
// marks direct uploads (never update-checked).
export interface ModMeta {
  provider: string;
  projectId?: string;
  projectName?: string;
  versionId?: string;
  versionNumber?: string;
  gameVersion?: string;
  loader?: string;
  sourceUrl?: string;
  installedAt?: string;
}

// One installed mod file, as returned by GET /servers/{name}/mods.
// meta is null/absent for unmanaged files (placed outside the panel).
export interface InstalledMod {
  name: string;
  size: number;
  modTime?: string;
  meta?: ModMeta | null;
}

// One available upgrade from GET /servers/{name}/mods/updates.
export interface ModUpdate {
  name: string;
  provider: string;
  projectId: string;
  projectName?: string;
  installedVersionId: string;
  installedVersionNumber?: string;
  latestVersionId: string;
  latestVersionNumber?: string;
  file: RegistryFile;
}

export interface ModUpdatesResponse {
  checkedAt: string;
  updates: ModUpdate[];
  errors?: { name: string; error: string }[];
}

// One reading from GET /servers/{name}/status (the agent resolves each
// declared metric to a value; empty when the command didn't match).
export interface StatusReading {
  id: string;
  displayName?: string;
  value: string;
  unit?: string;
}

// A Kubernetes probe. Only the timing fields are edited per-server; the
// action (httpGet / tcpSocket / exec) and anything else is carried through
// unchanged via the index signature.
export interface Probe {
  initialDelaySeconds?: number;
  periodSeconds?: number;
  timeoutSeconds?: number;
  failureThreshold?: number;
  successThreshold?: number;
  [key: string]: unknown;
}

export interface ProbeSet {
  readiness?: Probe;
  liveness?: Probe;
  startup?: Probe;
}

export type ProbeKind = "readiness" | "liveness" | "startup";

// One entry in a template's version catalog (spec.versions[]). Selecting it
// (GameServer.spec.version = id) pins the image and, when `loader` keys into
// capabilities.mods.loaders, that loader's per-(version+loader) mod volume.
export interface GameVersion {
  id: string;
  displayName: string;
  env?: EnvVar[];
  image?: string;
  loader?: string;
  default?: boolean;
  // Clean upstream version token (e.g. "1.21.4") passed to a mod registry
  // to filter results; distinct from `id` (a Gameplane selector).
  gameVersion?: string;
  // Set only on an entry resolved from the template's customVersion rule
  // (spec 050); never part of a template catalog.
  custom?: boolean;
}

// A template's rule for typed game versions (GameTemplate.spec.customVersion,
// spec 050).
export interface CustomVersionRule {
  displayName?: string;
  placeholder?: string;
  pattern: string;
  /** Scoped selections include runtime tags and omit the launch environment. */
  selectionOnly?: boolean;
  versionEnv?: string;
  loaders: CustomVersionLoader[];
  images: CustomVersionImage[];
  snapshotImages?: CustomVersionImage[];
}

export interface CustomVersionLoader {
  loader: string;
  displayName: string;
  env?: EnvVar[];
}

export interface CustomVersionImage {
  below?: string;
  image?: string;
  runtimeTag?: string;
}

// A typed game version and the loader to run it with
// (GameServer.spec.customVersion, spec 050).
export interface CustomVersionSelection {
  version: string;
  loader: string;
}

// A search hit from the mod-registry browse endpoint, normalized across
// providers (GET /servers/{name}/mods/registry/search).
export interface RegistryProject {
  id: string;
  slug?: string;
  title: string;
  description?: string;
  author?: string;
  iconUrl?: string;
  downloads?: number;
  pageUrl?: string;
  provider: ModRegistryProvider;
}

// A downloadable artifact of a RegistryVersion; downloadUrl is handed to
// the existing install endpoint. requiresAuth marks files the portal only
// serves with the user's own credentials (e.g. Factorio's username+token
// query params) — the UI offers a from-URL handoff instead of one-click
// install.
export interface RegistryFile {
  filename: string;
  downloadUrl: string;
  size?: number;
  primary?: boolean;
  requiresAuth?: boolean;
}

// One release of a RegistryProject (newest first), already filtered to the
// active loader + game version by the API.
export interface RegistryVersion {
  id: string;
  name?: string;
  versionNumber?: string;
  gameVersions?: string[];
  loaders?: string[];
  // Provider-reported release channel; absent when the provider does not say.
  releaseType?: "release" | "beta" | "alpha";
  // RFC 3339 publish time; absent when unknown.
  publishedAt?: string;
  // All-loaders browse only: the template version entry (id and display name)
  // the server runs to host this pack version. Absent otherwise.
  serverVersion?: string;
  serverVersionName?: string;
  // All-loaders browse only: the custom version the server runs to host this
  // pack version when no catalog entry can (spec 050); then serverVersion is
  // absent and serverVersionName labels the custom version.
  customVersion?: CustomVersionSelection;
  files: RegistryFile[];
}

export interface GameTemplate {
  metadata: ObjectMeta;
  spec: {
    displayName: string;
    game: string;
    categories?: string[];
    version: string;
    description?: string;
    serverAccess?: {
      permissions?: Array<{id: string; action: string; selector?: {field?: string; actionId?: string; path?: string; mode?: "exact" | "subtree"}}>;
      roles?: Array<{id: string; displayName: string; permissions: string[]}>;
      baseRoleAdditions?: Array<{baseRole: string; permissions: string[]}>;
      baseRoleRecommendations?: Array<{baseRole: string; permissions: string[]}>;
    };
    icon?: string;
    accentColor?: string;
    image: string;
    command?: string[];
    versions?: GameVersion[];
    customVersion?: CustomVersionRule;
    env?: EnvVar[];
    resources?: ResourceRequirements;
    // Ports the game listens on. wakeProtocol picks the wake sentinel's parser
    // for the port while the server sleeps; the CRD defaults it to "generic",
    // and "none" means the port never wakes the server.
    ports?: Array<{
      name: string;
      containerPort: number;
      protocol?: string;
      advertise: boolean;
      wakeProtocol?: "minecraft" | "terraria" | "generic" | "none";
    }>;
    // DNS SRV records published for servers of this template (spec 046).
    srv?: GameTemplateSRV[];
    logPath?: string;
    /** Effective template projection for readers who cannot see the file path. */
    hasGameLog?: boolean;
    consoleMode?: "rcon" | "pty" | "none";
    // authentication: whether the console requires a password (default true).
    // false means no password Secret is minted (e.g. Nuclear Option's loopback port).
    rcon?: { protocol?: string; port?: number; authentication?: boolean; passwordEnv?: string; passwordSecretRef?: SecretKeyRef };
    probes?: ProbeSet;
    // Default pod shutdown time for this game, in seconds (1–600).
    terminationGracePeriodSeconds?: number;
    capabilities?: GameCapabilities;
    configSchema?: Array<{
      name: string;
      displayName?: string;
      description?: string;
      type: "string" | "int" | "bool" | "enum" | "password";
      default?: string;
      enum?: string[];
      required?: boolean;
      target?: "env" | "file";
      // Env var the value is exported as instead of name (target "env").
      envName?: string;
      // Authoritative only for a limited placement response. Full templates
      // derive this from the environment written by the content controls.
      contentControl?: "mods" | "modpack" | "appendMods" | "protected";
      autoFromMemoryLimit?: { percent: number };
      applyOnRestart?: boolean;
      // Bounds mirror the CRD ConfigField: min/max apply to int fields,
      // minLength/maxLength to string and password fields (bytes).
      min?: number;
      max?: number;
      minLength?: number;
      maxLength?: number;
    }>;
    security?: GameTemplateSecurity;
  };
  status?: {
    inUseCount?: number;
    conditions?: Array<{
      type: string;
      status: string;
      reason?: string;
      message?: string;
    }>;
  };
}

export type GameServerPhase =
  | "Pending" | "Starting" | "Running" | "Stopping" | "Stopped" | "Suspended" | "Failed";

export type Expose = "ClusterIP" | "NodePort" | "LoadBalancer" | "Hostport";

export interface SecretKeyRef {
  name: string;
  key: string;
  optional?: boolean;
}

export interface EnvVar {
  name: string;
  value?: string;
  valueFrom?: {
    secretKeyRef?: SecretKeyRef;
  };
}

export interface ResourceRequirements {
  requests?: Partial<Record<"cpu" | "memory", string>>;
  limits?: Partial<Record<"cpu" | "memory", string>>;
}

export interface Toleration {
  key?: string;
  operator?: "Exists" | "Equal";
  value?: string;
  effect?: "NoSchedule" | "PreferNoSchedule" | "NoExecute";
  tolerationSeconds?: number;
}

export interface PortOverride {
  name: string;
  servicePort?: number;
  nodePort?: number;
}

export interface RemotePortMapping {
  name: string;
  remotePort: number;
}

export interface FrpTunnelSpec {
  serverAddr: string;
  serverPort?: number;
  caCertificate?: string;
  remotePorts: RemotePortMapping[];
}

export interface TailscaleTunnelSpec {
  hostname?: string;
  tags?: string[];
}

export interface PlayitTunnelSpec {
  tunnelName?: string;
}

export interface GameServerTunnel {
  enabled?: boolean;
  provider: "frp" | "tailscale" | "playit";
  credentialsSecretRef?: { name: string };
  frp?: FrpTunnelSpec;
  tailscale?: TailscaleTunnelSpec;
  playit?: PlayitTunnelSpec;
}

export interface GameServerNetworking {
  expose?: Expose;
  hostname?: string;
  serviceAnnotations?: Record<string, string>;
  portOverrides?: PortOverride[];
  sourceRanges?: string[];
  // The Service's loadBalancerClass; honored only for expose: LoadBalancer.
  loadBalancerClass?: string;
  // Load-balancer address pool to allocate from; honored only for
  // expose: LoadBalancer, and only when the cluster runs a supported
  // address manager (MetalLB or Cilium LB-IPAM).
  addressPool?: string;
  // Specific IP to request from that pool. Format is validated
  // operator-side, not by the CRD.
  address?: string;
  tunnel?: GameServerTunnel;
  // DNS publication for this server (spec 046). Absent means publish: true.
  dns?: GameServerDNS;
}

// One template port's public address and port, when a router or edge forwards
// traffic to the server (spec 046). Wins over the address the operator derives.
export interface DNSPublicMapping {
  port: string;
  address: string;
  publicPort: number;
}

export interface GameServerDNS {
  // false stops Gameplane writing this server's records. Absent means true.
  publish?: boolean;
  publicMappings?: DNSPublicMapping[];
}

export interface GameServerStorage {
  size?: string;
  storageClassName?: string;
  mountPath?: string;
}

// Idle auto-sleep configuration (GameServer.spec.idle). Named rather than
// inlined so the settings form can pass a whole draft around without
// restating the shape.
export interface IdleSpec {
  enabled?: boolean;
  // 5–1440, default 30 (bounds mirror the CRD).
  afterMinutes?: number;
  // Five-field cron expressions, max 8.
  wakeWindows?: string[];
  // Whether to arm the wake sentinel while asleep: a small pod holds the
  // server's advertised ports and wakes it when a player joins.
  wakeOnConnect?: boolean;
}

// GameServer.spec.capture — opt-in flag for the network-capture sidecar,
// plus an optional per-server override of the cluster's default retention
// window. Mirrors CaptureConfiguration (data-model.md; operator/api/
// v1alpha1/gameserver_types.go). Disabling does NOT remove an already
// -injected ephemeral capture container — see CaptureStatus.ready below.
export interface CaptureConfiguration {
  enabled?: boolean;
  // Dashboard retention overrides accept 60..604800 seconds, subject to the site ceiling.
  retentionSeconds?: number;
}

// GameServer.status.capture — observed state of the capture sidecar for
// this server. Mirrors the API's captureStatusResp (api/internal/handlers/
// capture.go) and the CRD's status.capture.{...}; on the wire
// activeCapture/lastCaptureTime are JSON `null` (not an omitted key) when
// unset, so both are typed nullable rather than optional.
export interface CaptureStatus {
  ready: boolean;
  activeCapture: string | null;
  lastCaptureTime: string | null;
  sidecarRestarts: number;
}

export type CapturePhase = "Pending" | "Running" | "Completed" | "Failed" | "Expired";

// A single packet capture, as returned by the capture-start/-stop/list/get
// endpoints (api/internal/handlers/capture.go's captureStartResp/
// captureStopResp/captureItem/captureGetResp — merged into one shape here
// since the same object is passed through the dashboard's capture widget
// regardless of which endpoint produced it). Not every field is present on
// every response: maxDurationSeconds/maxSizeBytes/ttlSecondsAfterFinished
// are start-only, stoppingReason is stop-only, expiresAt appears once the
// capture has completed. startedAt/completedAt are "" (not null) until set
// — the API's formatOptionalTime never emits null.
export interface NetworkCapture {
  controls?: { stop: boolean; download: boolean; delete: boolean };
  uid: string;
  captureId: string;
  phase: CapturePhase;
  serverName: string;
  filter: string;
  maxDurationSeconds?: number;
  maxSizeBytes?: number;
  ttlSecondsAfterFinished?: number;
  createdAt: string;
  startedAt: string;
  completedAt: string;
  bytesWritten: number;
  packetsWritten: number;
  expiresAt?: string;
  stoppingReason?:
    | "user_requested"
    | "max_duration_reached"
    | "max_size_reached"
    | "pod_restarted"
    | "error";
}

// GET /servers/{name}:captures response envelope.
export interface NetworkCaptureList {
  captures: NetworkCapture[];
  total: number;
  limit: number;
  offset: number;
}

export interface InlineBackupPolicy {
  schedule: string;
  repoRef: { name: string; key: string };
  powerPolicy?: "preserve" | "stop-copy-restart";
  volumePolicy?: "primary-only" | "all-data";
  retention?: {
    keepLast?: number;
    keepHourly?: number;
    keepDaily?: number;
    keepWeekly?: number;
    keepMonthly?: number;
    keepYearly?: number;
  };
  suspend?: boolean;
}

export interface GameServerEndpoint {
  name: string;
  // The address players connect to: the Service's, or the server's hostname.
  host: string;
  // The address the Service was assigned, when host is an advertised hostname.
  serviceAddress?: string;
  port: number;
  protocol?: string;
  // Tailscale endpoints are tailnet-private only, not reachable from the internet.
  private?: boolean;
  tunnelProvider?: string;
  // Address pool the load-balancer address was allocated from; set by the
  // reconciler, never by the user.
  pool?: string;
}

// Spec 030: per-server security overrides and module defaults.
export type SecuritySetting = "runAsUser" | "runAsGroup" | "fsGroup" | "volumeOwnershipCheck";
export type VolumeOwnershipCheck = "EveryStart" | "OnlyWhenWrong";
export type SecuritySource = "ModuleDefault" | "Override" | "ImageDefaultOverride" | "ImageDefault" | "BuiltInDefault";
export interface SecurityIDOverride { value?: number; useImageDefault?: true }
export interface GameServerSecuritySpec { runAsUser?: SecurityIDOverride; runAsGroup?: SecurityIDOverride; fsGroup?: SecurityIDOverride; volumeOwnershipCheck?: VolumeOwnershipCheck }
export interface SecurityIDStatus { value?: number; source: SecuritySource }
export interface SecurityCheckStatus { value: VolumeOwnershipCheck; source: SecuritySource }
export interface SecuritySettings { runAsUser?: SecurityIDStatus; runAsGroup?: SecurityIDStatus; fsGroup?: SecurityIDStatus; volumeOwnershipCheck?: SecurityCheckStatus }
export interface GameServerSecurityStatus { desired?: SecuritySettings; applied?: SecuritySettings; pending?: boolean }
export interface SecurityRiskNote { reason?: string }
export interface GameTemplateSecurity { runAsUser?: number; runAsGroup?: number; fsGroup?: number; volumeOwnershipCheck?: VolumeOwnershipCheck; risky?: Partial<Record<SecuritySetting, SecurityRiskNote>> }
export interface SecuritySettingsResponse {
  cluster: string;
  policyVersion?: string;
  allowRootOverrides: boolean;
  present: boolean;
  canEnable?: boolean;
  canDisable?: boolean;
  restartImpact?: { visibleServers: number; partial: boolean };
}

export interface GameServer {
  /** Transport only. Send alongside the reviewed resourceVersion as a header. */
  settingsRevision?: string;
  metadata: ObjectMeta & { resourceVersion?: string };
  spec: {
    templateRef: { name: string };
    templateRollout?: { policy?: "Automatic" | "OnRequest"; requestedRevision?: string };
    suspend?: boolean;
    // Seconds the operator waits for the template's stop sequence to run
    // over RCON before scaling the pod down (soft-stop). Range 0–600,
    // default 30. No effect when the template declares no stop sequence.
    stopGracePeriodSeconds?: number;
    // Seconds Kubernetes waits after SIGTERM before killing the game pod, on
    // every kind of stop. Range 1–600; overrides the template's value, and
    // unset on both means the Kubernetes default of 30. Applies at next start.
    terminationGracePeriodSeconds?: number;
    image?: string;
    // Selects a GameTemplate.spec.versions[].id (image + per-loader mod
    // volume). Omit to use the template's default version.
    version?: string;
    // A typed game version run through the template's customVersion rule
    // (spec 050); never set together with `version`.
    customVersion?: CustomVersionSelection;
    config?: Record<string, string>;
    env?: EnvVar[];
    probes?: ProbeSet;
    resources?: ResourceRequirements;
    storage?: GameServerStorage;
    networking?: GameServerNetworking;
    backupPolicy?: InlineBackupPolicy;
    nodeSelector?: Record<string, string>;
    tolerations?: Toleration[];
    affinity?: Record<string, unknown>;
    serviceAccountName?: string;
    // Selected mods for a game whose server installs mods by id (see
    // GameTemplate.spec.capabilities.mods.idList). Absent/undefined for
    // file-drop games.
    mods?: { ids?: ModID[] };
    // Idle auto-sleep. Opt-in: when enabled, the operator scales the server
    // to zero after afterMinutes of zero reported players, and brings it back
    // on a wakeWindows cron tick or an explicit :wake.
    idle?: IdleSpec;
    // Opt-in packet-capture sidecar. See CaptureConfiguration's doc comment
    // for the enable/disable asymmetry (disable does not remove a running
    // ephemeral container).
    capture?: CaptureConfiguration;
    security?: GameServerSecuritySpec;
  };
  status?: {
    phase?: GameServerPhase;
    templateRevision?: { desired?: string; effective?: string; running?: string };
    endpoints?: GameServerEndpoint[];
    agent?: {
      lastHeartbeat?: string;
      playerQuery?: { podUID: string; observedAt: string };
      // null/absent means "unknown" (agent couldn't query the game, or
      // the heartbeat is stale and the API blanked it).
      playersOnline?: number | null;
      playersMax?: number;
      gameVersion?: string;
      // Resource usage the agent reads from its own cgroup + a statfs of
      // the data volume. null/absent means "unknown" (unreadable source,
      // or a stale heartbeat the API blanked) — render "—", not a zero.
      cpuMillicores?: number | null;
      cpuLimitMillicores?: number | null;
      memoryBytes?: number | null;
      memoryLimitBytes?: number | null;
      diskUsedBytes?: number | null;
      diskTotalBytes?: number | null;
      // Set by the API when the heartbeat is older than the freshness
      // window — the reported values are no longer current.
      stale?: boolean;
    };
    // Observed state of idle auto-sleep. `asleep` is the operator's own
    // marker and is distinct from spec.suspend, the user's power switch —
    // both surface as phase Suspended, so this field is the only thing that
    // tells an automatic sleep apart from a deliberate stop.
    idle?: {
      emptySince?: string;
      asleep?: boolean;
      asleepSince?: string;
      lastWakeTime?: string;
      // One short phrase from the operator explaining the current state —
      // why idle time is or isn't accruing. Render it as given.
      reason?: string;
    };
    // Ready / Progressing / Healthy. The operator refines Progressing's
    // message while Starting (e.g. "pulling the game image") — the
    // dashboard surfaces it as a provisioning sub-status.
    conditions?: Array<{
      type: string;
      status: string;
      reason?: string;
      message?: string;
      lastTransitionTime?: string;
    }>;
    // Per condition type, the values interpolated into that condition's
    // English message. Pair it with the condition's reason to render the
    // localized message (id condition.<type>.<reason>, lower-cased); the
    // condition's message stays the fallback.
    conditionArgs?: Record<string, Record<string, string>>;
    startedAt?: string;
    // Observed state of the capture sidecar for this server.
    capture?: CaptureStatus;
    security?: GameServerSecurityStatus;
    // Published DNS records of this server (spec 046). Absent when the
    // cluster runs no DNS hub or nothing was reconciled yet.
    dns?: GameServerDNSStatus;
  };
}

// A Kubernetes Event about a server's pod/StatefulSet/GameServer, as
// returned by GET /servers/{name}/events. Mirrors the API's PodEvent DTO.
export interface ServerEvent {
  id: string;
  time: string;
  type: string; // Normal | Warning
  reason: string;
  message: string;
  source: string;
  object: string;
  count: number;
}

export interface RecoveryRuntimeIdentity {
  image?: string;
  imageID?: string;
  gameBuild?: string;
}

export interface BackupCaptureManifest {
  runtime?: RecoveryRuntimeIdentity;
  formatVersion?: number;
  volumePolicy?: "primary-only" | "all-data";
  templateName?: string;
  templateRevision?: string;
  gameVersion?: string;
  state: "Recorded" | "LegacyUnknown";
  recordedAt?: string;
  serverUID?: string;
  strategy?: string;
  layoutSource?: string;
  quiesceOutcome?: string;
  volumes?: Array<{
    logicalName?: string;
    snapshotRoot?: string;
    recoveryPrerequisite?: string;
    claimName: string;
    claimUID?: string;
    mountPaths?: string[];
    included: boolean;
    classification: "data" | "rebuildable" | "unclassified";
    reason: string;
  }>;
}

export interface Backup {
  metadata: ObjectMeta & {resourceVersion?:string};
  accessTarget?: { name: string; uid: string };
  canDownload?: boolean;
  canRestore?: boolean;
  // strategy: restic-snapshot writes to a restic repo; volume-snapshot takes a
  // CSI snapshot and is restored by provisioning a NEW server from it.
  spec: { serverRef: { name: string }; strategy?: "restic-snapshot" | "volume-snapshot"; powerPolicy?: "preserve" | "stop-copy-restart"; volumePolicy?: "primary-only" | "all-data" };
  status?: {
    phase?: "Pending" | "Running" | "Succeeded" | "Failed";
    startTime?: string;
    completionTime?: string;
    snapshotID?: string;
    snapshotReady?: boolean;
    size?: string;
    bytesAdded?: string;
    // Bytes of server data at capture; absent = unknown (spec 042).
    dataSize?: string;
    captureManifest?: BackupCaptureManifest;
    conditions?: Array<{ type: string; status: string; reason?: string; message?: string }>;
  };
}

export interface BackupSchedule {
  apiVersion?: string;
  kind?: string;
  accessTarget?: {name:string;uid:string};
  serverManaged?: boolean;
  canToggle?: boolean;
  canDelete?: boolean;
  canOpenSettings?: boolean;
  metadata: ObjectMeta & {
    resourceVersion?: string;
    ownerReferences?: { kind: string; name: string; uid: string; controller?: boolean }[];
  };
  spec: {
    serverRef: { name: string };
    schedule: string;
    repoRef?: { name: string; key: string };
    strategy?: "restic-snapshot" | "volume-snapshot";
    volumeSnapshotClassName?: string;
    startingDeadlineSeconds?: number;
    concurrencyPolicy?: "Allow" | "Forbid" | "Replace";
    quiesce?: boolean;
    powerPolicy?: "preserve" | "stop-copy-restart";
    volumePolicy?: "primary-only" | "all-data";
    suspend?: boolean;
    retention?: {
      keepLast?: number;
      keepHourly?: number;
      keepDaily?: number;
      keepWeekly?: number;
      keepMonthly?: number;
      keepYearly?: number;
    };
  };
  status?: {
    lastSuccessfulTime?: string;
    nextScheduleTime?: string;
  };
}

export type RestorePhase =
  | "Pending" | "Receiving" | "AwaitingConfirmation" | "Suspending" | "Running" | "Resuming" | "Succeeded" | "Failed";

// Archive formats a backup can be downloaded as and an upload restore accepts (spec 041).
export type ArchiveFormat = "tar.gz" | "zip";

// Upload source of a Restore (spec 041); mirrors operator RestoreUpload.
export interface RestoreUploadSpec {
  fileName: string;
  format: ArchiveFormat;
  declaredBytes: number;
  confirmedTemplate?: string;
  // The user's choice for status.upload.topFolder: true uses the folder's contents.
  dropTopFolder?: boolean;
  confirmed?: boolean;
}

// Manifest fields shown before an upload restore is confirmed.
export interface ArchiveManifestSummary {
  runtime?: RecoveryRuntimeIdentity;
  formatVersion?: number;
  cluster?: string;
  namespace?: string;
  serverName?: string;
  serverUID?: string;
  templateName?: string;
  templateRevision?: string;
  gameVersion?: string;
  capturedAt?: string;
  volumes?: string[];
}

// Receive and check result of an upload restore; mirrors operator RestoreUploadStatus.
export interface RestoreUploadStatus {
  kind?: "gameplane" | "plain";
  manifest?: ArchiveManifestSummary;
  unpackedBytes?: number;
  // The one folder that holds every file of a plain archive, when there is one.
  topFolder?: string;
  warnings?: string[];
}

export interface Restore {
  metadata: ObjectMeta;
  accessTarget?: { name: string; uid: string };
  // Exactly one of backupRef and upload is set.
  spec: {
    backupRef?: { name: string };
    serverRef: { name: string };
    upload?: RestoreUploadSpec;
  };
  status?: {
    recoveryPlan?: {
      runtime?: RecoveryRuntimeIdentity;
      runtimeCompatibility?: "Unknown" | "Verified" | "Mismatch";
      backupUID: string;
      manifestDigest: string;
      targetUID: string;
      templateRevision: string;
      gameVersion: string;
      volumes: NonNullable<BackupCaptureManifest["volumes"]>;
    };
    upload?: RestoreUploadStatus;
    phase?: RestorePhase;
    snapshotID?: string;
    // What a restic restore keeps from its source Backup once the snapshot is pinned.
    source?: {
      backupUID?: string;
      repoSecretName: string;
      volumePolicy?: string;
      captureFormat?: string;
      captureManifest?: BackupCaptureManifest;
    };
    // Recovery point taken of the target's data before the restore wrote to it.
    preRestoreSnapshot?: {
      snapshotID: string;
      repoSecretName: string;
      takenAt?: string;
    };
    startTime?: string;
    completionTime?: string;
    message?: string;
  };
}

// BackupDestination is a labelled Kubernetes Secret holding restic repo
// credentials. The API only ever returns a redacted projection — the
// password is never shipped to the browser; `hasPassword` confirms it
// is stored. Posting just the name and password preserves the connection settings.
export interface BackupDestination {
  name: string;
  uid?: string;
  url: string;
  /** A query, fragment or part of the recipient was withheld. Never send the displayed value back. */
  urlRedacted?: boolean;
  /** Opaque, quoted precondition tied to the workload identity and Secret revision. */
  version?: string;
  hasPassword: boolean;
  // sftp: destinations only: the SSH private key and known_hosts are stored
  // (never returned).
  hasSSHKey?: boolean;
  // S3, B2 or Azure credentials are stored (never returned).
  hasCredentials?: boolean;
  createdAt?: string;
}

// Role names are open-ended now that custom roles exist. BuiltinRole is
// kept for the few places that special-case the seeded roles (e.g. the
// role badge colors).
export type UserRole = string;
export type BuiltinRole = "admin" | "operator" | "viewer";

// "pending" = local account that has never set a password (e.g. created
// before the admin attached one); "oidc" = bound to an external IdP via
// the oidc_links table; "local" = password-backed local account.
export type UserProvider = "local" | "oidc" | "pending";

/** Only a one-time creation or renewal response can carry the private URL. */
export interface Enrollment {
  userId: number;
  status: "existing" | "pending" | "manual" | "emailed" | "emailFailed" | "sending";
  setupUrl?: string;
}

export interface InvitationOptions {
  setupLinks: boolean;
  emailInvites: boolean;
}

// Where a user's role came from (spec 034, contracts/users-api.md): "sso" =
// each sign-in applies the SSO group rules; "sso_pending" = returned to SSO
// control, the rules apply at the next sign-in; "manual" = set by hand and
// never changed by sign-in.
export type UserRoleSource = "sso" | "sso_pending" | "manual";

export interface User {
  id: number;
  editable?: boolean;
  /** Only /users/me indicates a removed beta assignment. Never includes the target. */
  accessResetNotice?: boolean;
  username: string;
  displayName: string;
  email: string;
  role: UserRole;
  provider?: UserProvider;
  /** Server-projected renewal channel for an authorized issuer only. */
  enrollment?: "manual" | "email";
  // Every user payload carries it; optional only so payloads typed before
  // spec 034 still type-check. The dashboard shows it for non-local users.
  roleSource?: UserRoleSource;
  createdAt?: string;
  // Effective permission set keyed by namespace ("*" = cluster-wide; a "*"
  // permission means all). Present on /users/me; drives can()-based UI
  // gating. Absent elsewhere.
  permissions?: Record<string, string[]>;
  // Cluster-scoped permission structure: cluster id → namespace → sorted
  // permission names. Preserves cluster and namespace dimensions. When
  // present, can() uses this to mirror the backend's cluster-aware checks.
  // Omitted (omitempty) when there are no bindings. Present on /users/me.
  permissionsByCluster?: Record<string, Record<string, string[]>>;
  // Styling/theme preferences embedded by GET /users/me (absent on other
  // user payloads) — see UserThemePreferences below.
  preferences?: UserThemePreferences | null;
}

// User theme customization (specs/done_016-user-theme-customization): client-side
// representation of the user_preferences row (data-model.md §2.3).

// Base mode only — custom CSS is an overlay (customCssEnabled), not a mode.
// "installed" applies a theme package the user installed from a theme source
// (spec 043); its tokens come from installedTheme, never from the client.
export type ThemeType = "preset" | "custom_colors" | "installed";
export type ThemePresetId = "pink" | "legacy";
export type AppearanceMode = "light" | "dark" | "system";

export interface CustomColorConfig {
  accent: string; // #RRGGBB
  surface: string; // #RRGGBB
}

export interface UserThemePreferences {
  themeType: ThemeType;
  presetId: ThemePresetId;
  appearanceMode: AppearanceMode;
  // null when unset (the wire format sends JSON null, not an omitted key);
  // retained across preset/overlay changes, cleared only by reset (FR-012).
  customColors?: CustomColorConfig | null;
  // Overlay on/off; independent of themeType. Toggling never deletes customCss.
  customCssEnabled: boolean;
  customCss?: string | null;
  updatedAt?: string;
  // Saved dashboard language (BCP 47 tag). null or absent means no saved
  // choice: the app falls back to the browser, then the instance default.
  language?: string | null;
  // Spec 043: the installed theme in use (themeType "installed") and, when the
  // server sent it, the render data for that theme. Both are absent or null
  // unless themeType is "installed".
  installedThemeId?: number | null;
  installedTheme?: InstalledThemeRender | null;
}

// Render data for the installed theme in use (server-computed, validated).
export interface InstalledThemeRender {
  tokens: ThemeModeTokens;
  css: string | null;
  version: string;
}

// Portable export document (FR-014, data-model.md §2.4; full schema in
// contracts/theme-export.md).
export interface ThemeExport {
  format: "gameplane-theme";
  version: 1;
  // installed (spec 043) names the theme by source, name and version only:
  // installation ids and tokens are never exported.
  preferences: Omit<UserThemePreferences, "updatedAt" | "installedThemeId" | "installedTheme"> & {
    installed?: ThemeExportInstalled;
  };
}

export interface ThemeExportInstalled {
  source: string;
  name: string;
  version: string;
}

// ---- Theme marketplace (spec 043, contracts/themes-api.md) ----

// Token names are the 14 custom theme tokens (CUSTOM_THEME_TOKEN_NAMES).
// Same kebab-case names as CUSTOM_THEME_TOKEN_NAMES (lib/theme-derivation.ts) and
// themepkg/tokens.go, so a token map serializes straight into CSS variables.
export type ThemeTokenName =
  | "background" | "foreground" | "surface" | "surface-secondary" | "surface-tertiary"
  | "overlay" | "accent" | "accent-foreground" | "accent-soft" | "accent-soft-foreground"
  | "muted" | "border" | "focus" | "link";
// "#rrggbb" values.
export type ThemeTokens = Record<ThemeTokenName, string>;
export interface ThemeModeTokens {
  light?: ThemeTokens;
  dark?: ThemeTokens;
}

export type ThemeStatus = "valid" | "invalid" | "unverified";
export type ThemeMode = "light" | "dark";

export interface ThemeCatalogInstalled {
  version: string;
}

// One entry of GET /themes/catalog.
export interface ThemeCatalogItem {
  id: number;
  source: string;
  name: string;
  displayName: string;
  author: string;
  description: string;
  tags: string[];
  license: string;
  version: string;
  modes: ThemeMode[];
  status: ThemeStatus;
  lowContrast: boolean;
  installed?: ThemeCatalogInstalled;
  updateAvailable: boolean;
}

// A theme-source problem reported alongside the catalog.
export interface ThemeCatalogSourceError {
  name: string;
  lastError: string;
}

// GET /themes/catalog. themes is never null; sources lists enabled sources
// whose last refresh failed (empty when none).
export interface ThemeCatalogResponse {
  themes: ThemeCatalogItem[];
  sources: ThemeCatalogSourceError[];
}

export interface ThemeProblem {
  rule: string;
  detail: string;
  line?: number;
}

// GET /themes/catalog/{id}. tokens and css are present only for status "valid".
export interface ThemeCatalogDetail extends ThemeCatalogItem {
  changelog: string;
  homepage: string;
  problems: ThemeProblem[];
  tokens?: ThemeModeTokens;
  css?: string;
}

export interface InstalledTheme {
  id: number;
  source: string;
  name: string;
  displayName: string;
  version: string;
  modes: string[];
  updateAvailable: boolean;
  sourceRemoved: boolean;
  selected: boolean;
}

// POST /users/me/themes (201), GET /users/me/themes/{id}, POST .../update.
export interface InstalledThemeDetail extends InstalledTheme {
  tokens: ThemeModeTokens;
  css: string | null;
}

export interface ThemeInstallBody {
  catalogId: number;
  select?: boolean;
}

// Theme source (admin). refreshInterval is in seconds (>= 300).
export type ThemeSourceType = "oci" | "git" | "http" | "local";

export interface ThemeSourceOCISpec {
  url: string;
  themes: string[];
  insecure: boolean;
}

export interface ThemeSourceGitSpec {
  url: string;
  ref?: string;
  path?: string;
}

export interface ThemeSourceSpec {
  oci?: ThemeSourceOCISpec;
  git?: ThemeSourceGitSpec;
  http?: { url: string };
  local?: { path: string };
  allow?: string[];
}

export interface ThemeSourceVerifyKeyless {
  issuer: string;
  identity: string;
}

export interface ThemeSourceVerify {
  key?: string;
  keyless?: ThemeSourceVerifyKeyless;
  requireTransparencyLog?: boolean;
}

export interface ThemeSource {
  name: string;
  type: ThemeSourceType;
  spec: ThemeSourceSpec;
  verify: ThemeSourceVerify | null;
  // Name of the admin-made credential Secret in the credentials namespace,
  // like a module source's secretRef; never a Secret value.
  credentialSecret: string | null;
  refreshInterval: number;
  enabled: boolean;
  builtin: boolean;
  lastSyncAt: string | null;
  lastError: string | null;
  themeCount: number;
}

// POST /themes/sources and PUT /themes/sources/{name} body. name is taken
// from the path on PUT and ignored in the body.
export interface ThemeSourceInput {
  name: string;
  type: ThemeSourceType;
  spec: ThemeSourceSpec;
  verify?: ThemeSourceVerify | null;
  // Omitted keeps the stored Secret name on PUT; null clears it.
  credentialSecret?: string | null;
  refreshInterval?: number;
  enabled?: boolean;
}

// ---------------------------------------------------------------------
// DNS zones and hosted records (spec 046). The REST shapes of
// contracts/rest-api.md come first; the CRD mirrors (DNSZone, DNSRecordSet,
// operator/api/v1alpha1/dns*_types.go, T010) follow them.
// ---------------------------------------------------------------------

export type DNSZoneKind = "Provider" | "Hosted";
export type DNSProvider = "cloudflare" | "ovh" | "hetzner" | "rfc2136";
export type DNSZoneState =
  | "Connected"
  | "ManagerUnreachable"
  | "CredentialsRejected"
  | "ZoneNotFound"
  | "NoWritePermission"
  | "Pending";
export type DNSRecordType = "A" | "AAAA" | "CNAME" | "MX" | "TXT" | "SRV" | "CAA" | "NS";
export type DNSRecordState = "Published" | "Present" | "Pending" | "NotPublished";

export interface DNSZoneSOA {
  mname: string;
  rname: string;
  refresh: number;
  retry: number;
  expire: number;
  minimum: number;
}

export interface DNSZoneSecondary {
  address: string;
  /** Name of the Secret holding the TSIG key (name, algorithm, secret). */
  tsigSecretRef: string;
}

export interface DNSZoneHosted {
  soa: DNSZoneSOA;
  nameservers: string[];
  secondaries?: DNSZoneSecondary[];
}

/** One zone as returned by GET/POST/PATCH /dns/zones. Credential values are never returned. */
export interface DNSZoneView {
  name: string;
  zone: string;
  kind: DNSZoneKind;
  /** Omitted for Hosted zones. */
  provider?: DNSProvider;
  state: DNSZoneState;
  message: string;
  lastSyncTime: string | null;
  ownedRecords: number;
  credentialsSet: boolean;
  defaultTTL: number;
  paused: boolean;
  hosted?: DNSZoneHosted;
  /** Hosted zones only. */
  serial?: number;
  cluster: string;
}

/** Provider credentials, keyed by the provider's required keys. Write-only. */
export type DNSCredentials = Record<string, string>;

/** POST /dns/zones body. clusters[] overrides ?cluster= when given. */
export interface DNSZoneCreate {
  zone: string;
  kind: DNSZoneKind;
  provider?: DNSProvider;
  credentials?: DNSCredentials;
  defaultTTL?: number;
  hosted?: DNSZoneHosted;
  clusters?: string[];
}

/** PATCH /dns/zones/{name} body. At least one field. Zone and kind cannot change. */
export interface DNSZonePatch {
  defaultTTL?: number;
  credentials?: DNSCredentials;
  hosted?: DNSZoneHosted;
  paused?: boolean;
}

/** One cluster's zone in a multi-cluster create response. */
export interface DNSZoneClusterView {
  cluster: string;
  zone: DNSZoneView;
}

/** POST /dns/zones response: the zone view for one cluster, or { items } for several. */
export type DNSZoneCreateResult = DNSZoneView | { items: DNSZoneClusterView[] };

export interface DNSZoneList {
  items: DNSZoneView[];
}

export interface DNSZoneTestResult {
  state: DNSZoneState;
  message: string;
}

/** One record row. owner "admin" is an Admin record, "gameplane" a GameServer or hub-owned record. */
export interface DNSRecordRow {
  id: string;
  name: string;
  type: DNSRecordType;
  ttl: number;
  values: string[];
  owner: "admin" | "gameplane";
  /** The owning GameServer's name, on gameplane rows only. */
  server?: string;
  state: DNSRecordState;
}

/** POST /dns/zones/{name}/records body. */
export interface DNSRecordInput {
  name: string;
  type: DNSRecordType;
  ttl: number;
  values: string[];
}

/** PUT /dns/zones/{name}/records/{id} body. name and type keep their value when omitted. */
export interface DNSRecordPatch {
  name?: string;
  type?: DNSRecordType;
  ttl: number;
  values: string[];
}

export interface DNSImportRejected {
  line: number;
  text: string;
  reason: string;
}

/** POST /dns/zones/{name}/import response. */
export interface DNSImportResult {
  parsed: number;
  ignored: number;
  rejected: DNSImportRejected[];
}

// One SRV record a GameTemplate declares for a template port (spec.srv[]).
export interface GameTemplateSRV {
  /** RFC 6335 service name without the leading underscore, e.g. "minecraft". */
  service: string;
  protocol: "tcp" | "udp";
  /** Name of an advertised spec.ports entry. */
  port: string;
  priority?: number;
  weight?: number;
}

/** One desired record of a DNSRecordSet: FQDN name without a trailing dot. */
export interface DNSRecord {
  name: string;
  type: DNSRecordType;
  ttl: number;
  values: string[];
}

/** Observed state of one desired record (DNSRecordSet.status.records[], GameServer.status.dns.records[]). */
export interface DNSRecordStatus {
  name: string;
  type: DNSRecordType;
  zone?: string;
  state?: DNSRecordState;
  /** Explains a state other than Published. */
  reason?: string;
  appliedValues?: string[];
  lastAppliedTime?: string;
}

export interface GameServerDNSStatus {
  /** Explains why nothing (or not everything) is published. */
  reason?: string;
  records?: DNSRecordStatus[];
}

export interface DNSRecordSet {
  metadata: ObjectMeta;
  spec: {
    owner: { kind: "GameServer" | "Admin"; name?: string };
    /** Admin record sets only. */
    zone?: string;
    records?: DNSRecord[];
  };
  status?: {
    observedGeneration?: number;
    records?: DNSRecordStatus[];
  };
}

export interface DNSZone {
  metadata: ObjectMeta;
  spec: {
    zone: string;
    kind: DNSZoneKind;
    provider?: DNSProvider;
    credentialsSecretRef?: string;
    defaultTTL?: number;
    paused?: boolean;
    hosted?: DNSZoneHosted;
  };
  status?: {
    state?: DNSZoneState;
    message?: string;
    lastSyncTime?: string;
    ownedRecords?: number;
    /** Hosted zones only. */
    serial?: number;
    conditions?: Array<{ type: string; status: string; reason?: string; message?: string; lastTransitionTime?: string }>;
  };
}

// A named set of catalog permissions.
export interface Role {
  transferable?: boolean;
  editable?: boolean;
  deletable?: boolean;
  selections?: Record<string,string[]>;
  name: string;
  description: string;
  builtin: boolean;
  permissions: string[];
  /** What an editable built-in role shipped with; absent on every other role. */
  defaults?: { description: string; permissions: string[] };
}

// One grantable permission and whether it is namespaced.
export interface Permission {
  key: string;
  label: string;
  namespaced: boolean;
  broad?: boolean;
  overlaps?: string[];
}

// Permissions grouped by resource, for the permission picker.
export interface PermissionGroup {
  resource: string;
  label: string;
  permissions: Permission[];
}

// A user's role grant in a namespace ("*" = cluster-wide).
export interface RoleBinding {
  roleName: string;
  namespace: string;
  /** Omitted by older API responses for local bindings. */
  cluster?: string;
}

export type ExtendedUser = User;

export interface List<T> {
  items: T[];
}

export type StorageCapacitySource = "node-ephemeral" | "openebs-lvm";

export interface ClusterStats {
  usage?: Partial<Record<"cpu" | "memory", { capacity: number; measuredCapacity: number; used?: number }>>;
  nodes?: number;
  totalStorageBytes?: number;
  usedStorageBytes?: number;
  /** Omitted by older API responses, which report node ephemeral capacity. */
  storageCapacitySource?: StorageCapacitySource;
}

export interface ClusterNode {
  name: string;
  roles?: string[];
  status?: "Ready" | "NotReady" | string;
  uptime?: string;
  startedAt?: string;
  pods?: { used?: number; capacity?: number };
  cpu?: { used?: number; capacity?: number };
  memory?: { used?: number; capacity?: number };
  labels?: string[];
}

export interface ClusterView {
  nodes?: ClusterNode[];
  version?: string;
  name?: string;
  ready?: number;
  total?: number;
}

export interface ClusterInfo {
  clusterName?: string;
  version?: string; // Kubernetes server version
  gameplaneVersion?: string; // Gameplane control-plane build
  clusterOps?: boolean; // node-join / kubeconfig minting enabled on this install
  updateChannel?: string; // informational chart updates.channel label
}

export interface NodeJoinInfo {
  command: string;
  token: string;
  caCertHash: string;
  endpoint: string;
  expiresAt: string;
}

export interface ClusterRegistry {
  /** Readable role or assignment scopes. "*" denotes the whole cluster. */
  accessScopes?: string[];
  registrationActions?: string[];
  registrationUID?: string;
  clusterOps?: boolean;
  canReadSftp?: boolean;
  name: string;
  displayName: string;
  controlPlaneNamespace?: string;
  phase: "Healthy" | "Unhealthy" | "Unknown" | "";
  message?: string;
  serverVersion?: string;
  lastCheckTime?: string;
  /** Explicit selected-cluster inventory capability; absent on older APIs. */
  canViewInventory?: boolean;
  canViewHealth?: boolean;
}

export interface LoginProvider {
  name?: string; // route slug for /auth/oidc/{name}/start ("helm" = the Helm-flag provider)
  kind: "local" | "oidc" | string;
  label: string;
}

export interface LoginProvidersResp {
  providers: LoginProvider[];
  /** Install-wide setting: skip the login page when one SSO provider is the only method; absent on older APIs. */
  autoRedirect?: boolean;
}

export interface LoginResponse {
  user: User;
  csrf: string;
}

export interface PlayerCapabilities {
  kick: boolean;
  ban: boolean;
  unban: boolean;
  whitelist?: boolean;
  operators?: boolean;
}

export interface PlayerEntry {
  steamId?: string;
  name?: string;
  targets?: Record<string,string>;
  faction?: string;
  displayName?: string;
}

export interface PlayersResp {
  /** Omitted for roster-only views. -1 when the agent cannot determine the count. */
  online?: number;
  /** Omitted for roster-only views. -1 when the agent cannot determine the cap. */
  max?: number;
  players: string[];
  /** Structured roster (Nuclear Option): Steam ID, optional faction and resolved display name. Other games omit it. */
  entries?: PlayerEntry[];
  asOf?: string;
  capabilities: PlayerCapabilities;
}

export interface ServerOperator {
  name: string;
  uuid?: string;
}

export interface BannedPlayer {
  name: string;
  targets?: Record<string,string>;
  reason?: string;
  source?: string;
}

export interface AuditEvent {
  id: number;
  ts: string;
  actor: string;
  method: string;
  path: string;
  target?: string;
  status: number;
  ip?: string;
  /** Why the row was written, such as a security override's before and after (spec 030). */
  reason?: string;
  /** "sftp" for a request made through the SFTP endpoint (spec 040), absent otherwise. */
  source?: string;
}

export interface AuditVerifyResult {
  ok: boolean;
  firstBadId?: number;
  checked: number;
  message: string;
}

// Module catalog types — shape of /modules and /modules/* responses.

export type ModuleSourceType = "oci" | "git" | "http" | "local" | "upload";

export interface OCISourceSpec {
  url: string;
  modules: Array<{ name: string }>;
  insecure?: boolean;
  pullSecretRef?: { name: string };
}

export interface GitSourceSpec {
  url: string;
  ref?: string;
  subPath?: string;
  secretRef?: { name: string };
}

export interface HTTPSourceSpec {
  url: string;
  secretRef?: { name: string };
  insecure?: boolean;
}

export interface LocalSourceSpec {
  path?: string;
}

// Keyless (Fulcio) cosign verification: the signing certificate must carry
// this OIDC issuer and SAN identity.
export interface ModuleVerifyKeyless {
  issuer: string;
  identity: string;
}

// Cosign signature policy mirroring ModuleSource.spec.verify. Exactly one of
// key/keyless is set. The CRD restricts verify to OCI sources via CEL.
export interface ModuleVerifySpec {
  // Keyed verification: a Secret holding the cosign public key (cosign.pub).
  key?: { name: string };
  keyless?: ModuleVerifyKeyless;
  // Also require Sigstore transparency-log (Rekor) inclusion evidence. Only
  // meaningful with `key` — keyless always enforces the log. Off by default so
  // air-gapped clusters keep verifying offline-signed bundles.
  requireTransparencyLog?: boolean;
}

// Discriminated union mirroring ModuleSourceSpec on the CRD: exactly
// the nested config matching `type` is set (upload needs none).
export interface ModuleSourceSpec {
  type?: ModuleSourceType;
  oci?: OCISourceSpec;
  git?: GitSourceSpec;
  http?: HTTPSourceSpec;
  local?: LocalSourceSpec;
  allow?: string[];
  refreshInterval?: string;
  // Only meaningful for OCI sources (CEL-enforced on the CRD).
  verify?: ModuleVerifySpec;
}

export interface ModuleEntry {
  name: string;
  displayName?: string;
  summary?: string;
  game?: string;
  icon?: string;
  reference?: string;
  versions?: string[];
  latestVersion?: string;
  digest?: string;
}

// SourceRef names one ModuleSource offering a catalog entry, with its
// type so the UI can badge where the module comes from.
export interface SourceRef {
  name: string;
  type: ModuleSourceType;
  versions?: string[];
  latestVersion?: string;
}

export interface ModuleSource {
  metadata: ObjectMeta;
  spec: ModuleSourceSpec;
  // A projected URL may omit private recipient data. Never send it over a changed transport.
  urlRedacted?: boolean;
  status?: {
    lastSync?: string;
    modules?: ModuleEntry[];
    conditions?: Array<{
      type: string;
      status: string;
      reason?: string;
      message?: string;
      lastTransitionTime?: string;
    }>;
  };
}

export type ModulePhase = "Pending" | "Pulling" | "Ready" | "Failed";

export interface Module {
  metadata: ObjectMeta;
  spec: {
    source: { name: string };
    name: string;
    version?: string;
  };
  status?: {
    phase?: ModulePhase;
    appliedVersion?: string;
    appliedDigest?: string;
    verifiedDigest?: string;
    verifyPolicy?: string;
    appliedTemplate?: string;
    previousVersion?: string;
    previousDigest?: string;
    lastError?: string;
    conditions?: Array<{
      type: string;
      status: string;
      reason?: string;
      message?: string;
    }>;
  };
}

// CatalogEntry is the merged-view row served by /modules/catalog. The
// API joins each ModuleSource.status.modules with the live Module CRs
// to produce one row per logical module name.
export interface CatalogEntry {
  name: string;
  displayName?: string;
  summary?: string;
  game?: string;
  categories?: string[];
  icon?: string;
  sources: SourceRef[];
  versions?: string[];
  latestVersion?: string;
  digest?: string;
  installed: boolean;
  installedVersion?: string;
  installedFrom?: string; // ModuleSource name
  moduleName?: string;    // Module CR name (= GameTemplate name)
  phase?: ModulePhase;
  lastError?: string;
  appliedDigest?: string;    // digest of the installed bundle
  // verifiedDigest is set only when the operator actually ran cosign
  // verification for this install (Module.status.verifiedDigest); empty if
  // the source had no verify policy at install time, or the module predates
  // this field. verifyPolicy is the mode ("keyed"/"keyless") that produced
  // it, empty whenever verifiedDigest is.
  verifiedDigest?: string;
  verifyPolicy?: string;
  previousVersion?: string;  // rollback target (operator-owned)
  previousDigest?: string;
  // pinnedVersion is the Module's desired spec.version (what it's pinned to);
  // differs from installedVersion when a pin failed to apply. Empty = latest.
  pinnedVersion?: string;
  // reason is the Ready-condition reason (e.g. "VersionUnavailable") so the
  // UI can act on WHY a module failed.
  reason?: string;
  // changelogState describes the release notes of the offered version (spec 059).
  changelogState?: ChangelogState;
  // updateVersion is the newest version of the copy's own source, when that is
  // newer than the installed one. updateImportant: it still needs a confirmation.
  updateVersion?: string;
  updateImportant?: boolean;
  heldUpdate?: HeldModuleUpdate;
}

/** Whether release notes can be read. Empty until the operator looked for them. */
export type ChangelogState = "Available" | "None" | "Invalid" | "Unverified" | "";

/** The version that a module without a fixed version does not install by itself. */
export interface HeldModuleUpdate {
  version: string;
  reason: "ImportantNotes" | "NotesInvalid";
  importantVersions?: string[];
  digest?: string;
}

export interface ModuleRelease {
  version: string;
  date?: string; // YYYY-MM-DD
  important?: boolean;
  notes: string; // untrusted text of the module's author
}

export interface ModuleHistory {
  module: string;
  version: string;
  changelogState: ChangelogState;
  releases: ModuleRelease[];
}

/** What an update of an installed module brings (GET /modules/{name}/update). */
export interface ModuleUpdate {
  module: string;
  source: string;
  installedVersion: string;
  targetVersion: string;
  follows: boolean;
  held: boolean;
  changelogState: ChangelogState;
  requiresConfirmation: boolean;
  notesFingerprint: string;
  releases: ModuleRelease[]; // newest first
  missingVersions: string[];
  homepage?: string;
  servers: {
    items: { namespace: string; name: string; effect: "restarts" | "next-start" | "waits" }[];
    hidden: number;
  };
}

export interface ModuleUpdateRequest {
  version?: string;
  confirm?: { version: string; notesFingerprint: string };
}

/** The important release notes that concern one server. */
export interface ServerModuleNotes {
  module: string;
  runsVersion: string;
  installedVersion: string;
  offeredVersion: string;
  done: ModuleRelease[];
  ahead: ModuleRelease[];
  notesUnreadable: boolean;
}

// ShareLink mirrors the list/create response shapes from the API's shareResp
// (api/internal/handlers/shares.go). The token is only present in create
// responses; list/revoke never include it.
export interface ShareLink {
  id: string;
  createdAt: string; // RFC3339 timestamp
  expiresAt: string | null; // RFC3339 timestamp, or null = never expires
  revokedAt?: string | null; // RFC3339 timestamp, or null = active
  canStart: boolean;
  token?: string; // only in create response
}

// ShareLinkCreateRequest is the request body for POST /servers/{name}:shares.
// Callers send exactly one of `expiresAt` or `neverExpires: true` (OD-1/OD-5).
export interface ShareLinkCreateRequest {
  /** @deprecated for one release per OD-1/OD-5; prefer `expiresAt`/`neverExpires`. */
  expiresIn?: string; // e.g. "24h", "7d"; undefined = default (7 days)
  expiresAt?: string; // RFC3339 instant; the absolute replacement for expiresIn
  neverExpires?: boolean; // true = create a link with no expiry
  canStart: boolean;
}

// ShareAddr is the public address + port pair on the public resolve response.
export interface ShareAddr {
  host: string;
  port: number;
}

// ShareLinkPublic mirrors the sharePublicResp response shape from the API
// (api/internal/handlers/shares.go), returned by GET /shares/{token} without
// authentication. Older APIs omit the instance name and server description.
export interface ShareLinkPublic {
  serverName: string;
  instanceName?: string;
  description?: string;
  status: string; // e.g. "Running", "Asleep", "Failed"
  /** Explicit owner stop; optional for older API versions. */
  manuallyStopped?: boolean;
  /** This link permits waking and the server is not manually stopped. */
  canStart?: boolean;
  address?: ShareAddr; // undefined if no public endpoint is exposed
  playersOnline?: number; // undefined if not exposed by the game
}

// Add-ons (spec 058): GET /admin/addons.
export type AddonName =
  | "dns" | "sftp" | "mcp-server" | "audit-syslog-bridge" | "telemetry-receiver" | "monitoring" | "node-diagnostics";

/** Empty when the add-on is not installed. */
export type AddonState = "" | "ok" | "behind" | "ahead" | "unreadable";

export interface AddonEntry {
  name: AddonName;
  chart: string;
  installed: boolean;
  /** Empty when not installed or unreadable. */
  version: string;
  state: AddonState;
  /** Only for an add-on that is not installed. */
  installCommand?: string;
  /** Only for an add-on that is behind the panel. */
  upgradeCommand?: string;
  /** Set when something other than Helm manages the add-on. */
  manager?: AddonManager;
  /** What this user can start from the panel now. */
  action?: AddonAction;
  /** A run that is going on, or the last one when it failed. */
  run?: AddonRun;
}

export type AddonManager = "argocd" | "flux" | "other";
export type AddonAction = "install" | "upgrade";

export interface AddonRun {
  action: AddonAction;
  state: "running" | "failed";
  requestedBy: string;
  startedAt: string;
  error?: string;
}

/** Installing add-ons from the panel (addonInstaller.enabled in the main chart). */
export interface AddonInstall {
  /** False while the installer in the cluster does not report. */
  available: boolean;
  /** True for the main admin only. */
  allowed: boolean;
  /** The version an install or upgrade brings. */
  version?: string;
  namespace: string;
}

export interface AddonList {
  panelVersion: string;
  addons: AddonEntry[];
  /** Absent while installing from the panel is off. */
  install?: AddonInstall;
}

/** The keys of the install forms (addon/form.go); each add-on accepts only its own. */
export type AddonSettingKey =
  | "providers" | "zoneServiceType" | "serviceType" | "publicAddress" | "collectorAddress" | "protocol"
  | "storageSize" | "prometheusNamespace" | "releaseLabel" | "storageClass";

export interface AddonRunRequest {
  action: AddonAction;
  settings?: Partial<Record<AddonSettingKey, string>>;
}
