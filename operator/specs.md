# operator — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** github.com/GameplanePanel/gameplane/operator  
**Go version:** 1.27.3

## Purpose

The release-operator fleet runner in `hack/rollout/canary.py` uses the existing
OnRequest API to admit one named server at a time. A separate ConfigMap records
restore provenance, rollback rehearsal, client join and data checks, without
taking a server's lifecycle owner. See [the staged rollout procedure](../docs/template-rollouts.md#restored-world-fleet-procedure).

Backup manifests record `verified-freeze` only after a successful pod-bound
pause. Checkpoint-only and unsupported live copies receive weak consistency
conditions. Historical unqualified hook success remains readable with
unknown consistency. A drained source can establish stopped-copy consistency
for the included claims.

### Configuration at container startup

`GameTemplate.spec.configSchema[].applyOnRestart` opts an environment field
into an optional Secret key reference that exists in the Pod template for
every value, including an unset field. The reconciler stages the resolved
values in the GameServer's owned config Secret. The restart hash still covers
ordinary config values and the paths and source of rendered files. Files that
interpolate staged values are copied to the data volume at the next Pod start.

### Restricted workloads and node capture (#714)

`--restricted-workloads` applies nonroot, no escalation, drop ALL and
RuntimeDefault to game/config-init; incompatible numeric identities and Hostport exposure fail with
the existing Ready/Failed condition before workload creation. With
`--allow-image-default-user` (chart `podSecurity.enforceRestricted=auto`), a server
whose effective `runAsUser` is unset is not refused: it runs as the image's default
user with the legacy container settings, and its Pod carries
`gameplane.local/workload-security: image-default` instead of `restricted`. A
running workload keeps its profile, and the ids of its Restricted init containers,
until it next starts from zero replicas. Turning the flag off replaces the Pod of
such a server once it has a valid identity. Every game Pod
disables token automount and projects token/CA/namespace only into agent.
Token lifetime is 600–3600s (default 3600); shared PID remains for metrics.
Use NodePort or LoadBalancer for Restricted workloads. Config-init creates
files with the declared fsGroup as its primary group in both profiles and
reconciles copied entries' group-write permission only when needed, so an
already-correct root-owned file can be reused by the Restricted init UID.
Existing volumes still need compatible ownership before enabling Restricted.

Restricted Pods never receive the legacy capture ephemeral container.
`spec.capture.nodeDiagnostic` additionally requires cluster capture enablement
and the node diagnostics add-on, whose mounted record names the namespace and
storage class. The dedicated namespace must explicitly enforce
privileged and be separate from every configured game namespace, the control-plane,
agent CA and module namespaces, and the operator's actual `POD_NAMESPACE` when set.
Chart rendering and the operator, each time the record changes, reject overlaps; empty or wildcard protected
namespace entries fail closed rather than meaning all namespaces. Every reconcile checks
the recorded namespace against the configured namespace and rechecks live PSA
labels and namespace separation. Revocation drains workers before failure;
terminal/deleting captures retain cleanup but cannot rotate certificates in an
unauthorized namespace. A prefilled namespace annotation alone never skips
target binding or cleanup finalization. Live owner UIDs establish
GameServer→StatefulSet→Pod provenance; Pod UID, node and exact containerd ID are
pinned before worker creation. A target change drains work before releasing
the capture lock. A bounded, no-retry Job has hostPID and only SYS_ADMIN,
SYS_PTRACE/NET_RAW additions, no token/socket/hostPath. Duration <=3600s, bytes
<=900Mi, PVC 1Gi; deployment quota bounds aggregate retention. Linux/containerd
with eth0 is the supported target. Artifact serving uses a separate Restricted
Pod with per-capture mTLS. Direct reads cover diagnostic Secrets and resources.
Cross-namespace owner references are never used: a NetworkCapture finalizer
drains worker Pods, deletes a same-namespace ConfigMap anchor with foreground
GC, then releases finalization. TTL and GameServer owner GC drive this cleanup.
Terminal captures refresh artifact certificates without recreating targets.
The anchor is an ownerless ConfigMap named `capture-<capture UID>` in the recorded
diagnostics namespace. Its children must have that ConfigMap as their sole
controller and carry the same capture UID. A worker Pod normally belongs to
that anchor's Job. If orphan propagation removed the Job, cleanup also checks
the Pod's immutable worker command, mounted claim, capture ID, UID and recorded
target bindings. A label alone cannot authorize deletion. If the controller
reports an identity collision, inspect the live UIDs and owner references
before repairing the resource. Keep the capture lock until workers drain.
After a requested stop drains the worker Job and Pods, the operator persists
the finished timestamp once and retries unavailable artifact status for up to
two minutes. The capture remains nonterminal and retains its lock while waiting;
an expired window fails with the stopped-capture message. A stop before worker
binding still fails immediately.

The operator is a Kubernetes controller-runtime-based process that reconciles Gameplane Custom Resource Definitions (CRDs) into operational Kubernetes objects. It is the authoritative owner of all state transformations: a user must be able to `kubectl apply` a GameServer and achieve the same outcome as creating it via the dashboard API. The operator drives the full lifecycle of game servers, backups, restores, and module installation through a set of specialized reconcilers watching CRD status.

## Responsibilities

Expected write conflicts, create races and persisted lifecycle transitions
request a fresh reconcile after one second without reporting an error. Module
catalog/version waits use the existing one-minute source refresh floor as a
backstop; ModuleSource events can reconcile them sooner. Module deletion polls
every five seconds while a GameServer references its template and retains the
finalizer until those references are gone. These explicit waits use
`RequeueAfter`; genuine errors retain controller-runtime's exponential backoff.
Existing restore fence-write requeues and writer-drain polling remain unchanged,
and every resumed restore pass still verifies the workload fence and live writers.

- Preserve explicit optional numeric performance declarations in template capabilities passed to the agent; CRD validation restricts signal/unit pairs and finite decimal thresholds. Tunnel containers name port 8091 `health` (plain, `ok` or `not ok` only) and port 9092 `metrics-tls`, which the PodMonitor discovers. The operator issues `<server>-tunnel-tls` for it, mounts it at `/etc/gameplane/pki` and deletes it with the tunnel.

- **Relay health:** frp identities use GameServer UID without changing advertised port names. frp/Playit Deployments use one replica, Recreate, a wrapper startup probe and a provider readiness probe on TCP 8091. `TunnelReady` requires the current observed generation and updated/ready replicas with the new probe; legacy unprobed Pods cannot report success. Playit v1.0.10's cached IPC assignment cannot confirm a relay connection, so it reports unknown/not ready rather than optimistic success. Preserve `TunnelResources` defaults and override removal. See `docs/relay-health.md` for health bounds, migration and the provider limitation.

- **GameServer lifecycle:** reconcile GameServer CRs into StatefulSets, Services, PVCs, and pod-injected agent sidecars; manage pod affinity, RCON/console integration, file I/O, and graceful stop sequences.
- **Module installation:** pull OCI module bundles from remote or local sources, verify signatures (cosign), and materialize GameTemplate CRs; refresh source indexes periodically. Translation files (`locales/<tag>.json`) are carried by every module source (OCI layers, directory, git, HTTP archive, upload, `gp-module package` tarball) and validated against the ids derived from the module (`i18n/modlocale`); valid entries are written to the `<template>-locales` ConfigMap (owned by the GameTemplate, in the module ConfigMap namespace) and problems surface as the GameTemplate `LocalesValid` condition (reasons `Valid`, `InvalidEntries`, `LocalesTooLarge`, `WriteFailed`) and Warning events, never as an install failure. A file over 900 KiB, or a language that would push the bundle's locale files past 4 MiB together (counted in file-name order), is not read but reported by language tag as `LocalesTooLarge`. Events fire only when the problem list changes (fingerprint annotation `gameplane.local/locales-problems`). The ConfigMap is rewritten on each apply, not recreated if deleted while the Module stays converged. The operator records the digest of a pending publication in `gameplane.local/locales-pending` on the GameTemplate. It merges concurrent use-count updates after checking the original UID, generation, owner, template and locale report. A storage failure schedules a one-minute retry even for a Ready Module. The retry verifies the installed digest before publishing translations and leaves readiness and the template spec unchanged.
- **Backup & restore:** coordinate application-level quiesce with agent, spawn restic backup/restore Jobs, track snapshot IDs, and enforce retention policies.
- **Scheduled backups:** parse cron expressions, create Backup objects on schedule, apply retention rules (keep-daily, keep-hourly, etc.), and report schedule validity and retention status.
- **Remote cluster health:** periodically probe Kubernetes clusters reachable via kubeconfig Secrets, report connectivity and API-server health.
- **Agent orchestration:** generate per-GameServer mTLS certificates, bind RBAC to agents, expose operator-to-agent RPC for quiesce/unquiesce during backup.
- **Backup cleanup:** the UID-bound GameServer owner records the original game process and any outstanding autosave resume. The operator retries that obligation across restarts and records the verified outcome before releasing the owner. Kubernetes admission restricts Backup and Restore lifecycle annotations to the operator service account in managed game namespaces.
- **Fleet observability:** expose Prometheus metrics for GameServer, Backup, Restore and Cluster phases and BackupSchedule run times across the entire fleet.
- **CRD codegen:** curate operator/api/v1alpha1 type definitions; `make generate && make manifests` regenerates deepcopy, RBAC, and CRD YAML whenever types change.

### Capture identity for local and remote sidecars

The operator injects the GameServer UID into the capture sidecar and sends both
the server and NetworkCapture UIDs in capture-start requests. Status, stop and
expiry cleanup carry the same original owner and capture UIDs. This binds retained
capture bytes to their originating resources for authenticated local and remote
operations, even after sidecar restart or history eviction. Capture admission,
start, stop and expiry remain reconciler responsibilities. The gateway cannot
bypass them or operate an arbitrary pod. Existing game resources and storage are
not recreated to enable remote parity.

### Hostport port guard

`networking.expose=Hostport` binds each advertised port as a host port, and a
host port is a DNAT rule on the node's own addresses. The reconciler therefore
refuses Hostport as a workload rejection (Ready/Failed with the reason; a
held rollout to such a template is refused before it drains the server, and
a suspended server still scales down) when an advertised port is below 1024 or one the node itself serves: 2379/2380
(etcd), 6443 (API server), 8472 (flannel VXLAN), 10250/10255 (kubelet), 10256
(kube-proxy), 10257, 10259, 51820/51821 (flannel WireGuard)
(`validateHostportPorts`, `gameserver_hostport.go`). NodePort and LoadBalancer
are unaffected. Restore and forget pods, and frp and Tailscale tunnel pods,
mount no ServiceAccount token; only a playit tunnel runs as its own
ServiceAccount.

### Workload guards

These refusals are workload rejections too (Ready/Failed with the reason, a
suspended server still scales down; `gameserver_workload_guards.go`):

- **Sidecar ports** (`validateSidecarPorts`): a template may not advertise TCP
  8090 (agent mTLS control), 9090 (agent mTLS metrics) or 9091 (capture
  sidecar). The sidecars share the game pod's network namespace, so an
  advertised one would publish the sidecar on the game Service, Hostport or
  tunnel. UDP and unadvertised ports are unaffected. A held rollout to such a
  template is refused before it drains the server.
- **ServiceAccount override** (`validateServiceAccountOverride`): a
  `spec.serviceAccountName` may not name this server's own tunnel or sentinel
  account, a ServiceAccount another object controls (another server's agent,
  tunnel or sentinel account) or one labelled
  `app.kubernetes.io/managed-by: Helm` (chart component accounts). A missing
  account is left to the StatefulSet controller.
- **Image allowlist** (`validateImageOverride`, `validateTemplateImages`):
  with `--allowed-image-registry` set (repeatable; Helm
  `operator.allowedImageRegistries`), every image taken from user-writable
  data must sit under one of the registry hosts or host/path prefixes, on a
  path boundary, with Docker Hub short names expanded (`itzg/x` is
  `docker.io/itzg/x`): `spec.image`, and (when `spec.image` is empty) the
  selected version's image or the GameTemplate `spec.image` that the game
  container would run, plus `spec.agent.image` of the template. A refusal is a
  `workloadPolicyRejection`, reported like the other guards. Unset leaves
  every image open. Images from operator settings (default agent, config-init,
  sentinel, tunnel, capture, restic) are not checked.

The API already limits `spec.serviceAccountName` and `spec.image` to
administrators; the last two guards are the operator's own defence in depth.

### Hostport wake handoff

Hostport wake-on-connect keeps a durable endpoint node name and Node UID in
`gameplane.local/hostport-node` / `gameplane.local/hostport-node-uid`, captured from
the live game Pod before the first sleep. The current-node dashboard annotation
is independent. Sleep waits for the zero-replica StatefulSet generation to be
observed and for actual game Pod disappearance through the uncached API reader.
Wake foreground-deletes the sentinel and waits for its Deployment and all Pods
to disappear before scheduling the game. Both successor templates use required
node affinity for the recorded endpoint, combined with the game's scheduling
constraints; the sentinel carries its tolerations. Node gets are read-only RBAC.
`HostportWakeReady` reports listener readiness, each drain and unavailable or
unschedulable endpoints without blocking unrelated reconciliation. There is no
automatic endpoint migration. Healthy Hostport listeners rely on watches; the
five-second backstop runs only while `HostportWakeReady` is not True. Endpoint
diagnostics never replace an existing `Ready=False` game failure. Pending-listener
messages omit the endpoint node name until it has been recorded.

A missing or replaced endpoint Node forces the game StatefulSet to zero replicas
even if a replacement game Pod already exists. The stop-only path projects the
live GameServer's explicit lifecycle annotation verbatim, or clears a stale one,
so admitted rollouts can observe drainage without losing the endpoint fence.
A deleting Node with the original
UID permits only its owned original running game Pod to finish a bounded graceful
stop. Before issuing the stop, the operator durably switches the StatefulSet to
OnDelete and gates scheduling of replacement Pods, waiting for that generation to
be observed. The running Pod is not rolled. The save deadline/readiness check then
scales to zero; a Backup or inherited copy recovery retains its cleanup precedence
before any save/stop RPC. Pending, foreign or replacement Pods receive no save window. The
temporary gate and previous update strategy are restored during valid endpoint
reconciliation or the documented explicit migration. Cleanup validates saved
identities and strategy fields, preserving valid custom RollingUpdate and Recreate
strategies. Malformed or incomplete records retain the current update strategy
while removing only the operator's stop gate/annotation; they cannot block a
requested scale-down. The live Node
identity is checked again immediately before workload mutation, including
backup replica preservation and restore startup; existing container and scheduling
settings are otherwise retained. Normal StatefulSet rendering rejects planned
exposure mode, endpoint node name or Node UID that differ from the fresh GameServer
snapshot, so affinity cannot use an endpoint different from the one checked. The stop-only
identity-loss path retains priority over this retry. The sentinel Deployment also rechecks the live GameServer endpoint
and Node UID before mutation; a stale sleep plan cannot start a listener on a
replacement node. A transient NotReady condition on the same Node UID preserves an
existing running game or sleeping sentinel. Sentinel planning requires a running,
non-terminating Pod on that endpoint, and mutation preserves its Deployment without
rolling the template or raising replicas while the node is NotReady. Pending or
terminating Pods do not authorize a wake or a new sleep listener.

After restoring node capacity/readiness, reconciliation resumes automatically.
Before a template rollout drains a Hostport game, the operator reads the
recorded endpoint Node and compares its `kubernetes.io/arch` label with the
target template's `requiredNodeArchitecture`. A missing or different label on
that Node rejects adoption and reports the required migration. The game keeps
its current revision and endpoint. A resumed rollout rechecks the same constraint.
For intentional migration, suspend the server, wait for both game and sentinel
Pods to disappear, clear both durable endpoint annotations, update scheduling,
storage placement and the client-facing node address, then resume the game before
sleeping it again. Do not clear the annotations while a listener remains active.
An installation upgraded while already asleep without a recorded game node must
first start its game to establish placement. Hostport clients reconnect after
handoff; the historical "briefly Pending, self-heals" sequence in the archived
[July design](../docs/archive/superpowers/specs/2026-07-24-wake-on-connect-design.md#sequencing-and-port-handover)
is superseded by this specification. Service-backed wake retains its
established-session drain behavior. Auxiliary resource defaults are defined separately.

For ClusterIP, NodePort and LoadBalancer, an idle sleep request keeps the game
serving until the waker's readiness probe confirms every enabled listener has
bound. The operator then switches the public Service selector. It waits for
ready EndpointSlices for each Service IP family to point exclusively to the
owned waker on the advertised target ports before issuing a stop or scaling
down. During preparation, `status.idle.reason` reports the listener or routing
delay. A fresh positive player count cancels the pending sleep. If the count
becomes unknown or stale, the game keeps serving until the agent reports zero.
The operator
keeps the request in `gameplane.local/idle-sentinel-preparing` until cutover,
then moves its timestamp to `gameplane.local/idle-asleep-since` with a
resource-version check against competing updates.
On wake, the waker keeps serving until the public endpoints point to the ready
game. Existing proxied connections can then finish during the waker's drain.

A wake records its time in `gameplane.local/idle-last-wake`, in the same patch
that acknowledges the request. `status.idle.lastWakeTime` takes the later of that
annotation and its own value, so a lost status write does not lose the time.

The sentinel starts the join deadline before its Kubernetes wake PATCH, whose
separate five-second maximum fits inside that budget. Concurrent callers share
the in-flight PATCH result. UDP reads enqueue coalesced requests to one bounded
worker, and established TCP sessions use the longer session/drain context.

## Fleet cold-start admission

`--wake-start-limit` applies to native idle wakes and scheduled prewarming.
A positive limit reserves capacity in `gameplane-wake-starts` before the
operator acknowledges the wake request. A game-container readiness probe or
a successful declared A2S/RCON player query qualifies the current process.
The query evidence includes its source Pod UID and observation time, which
must be later than the game container's start. Service-backed wakes use the
same evidence to return traffic to the game. Zero keeps unlimited wake.

A waiting request can displace an unschedulable attempt. The operator fences
the parked workload at zero, observes that its Pod has gone, and requires a
new reservation for the retry. A slow world on an assigned worker keeps its
slot. The reservation and the parking state survive operator restarts. See
the [cold-wake qualification drill](../docs/wake-qualification.md).

## Template revision admission

- Admission and the final pin update compare credential recipients in
  the old and new effective schemas. These include typed passwords,
  `rcon.passwordEnv` and every provider's `apiKeyEnv`, even when the schema
  exposes the value as a string, integer, boolean or enum. A populated
  field or raw environment override, including a reference, cannot lose its
  protection or change recipients during rollout. Clear the old value before
  requesting such a change. Refusal preserves the existing pin and config.
  Field and template validation errors in status omit submitted values,
  enum choices and failed template expressions. Length bounds count UTF-8 bytes.
- The API can stamp `gameplane.local/protected-config-keys`, a JSON array of key
  names stamped by the API in the same Create as their config. Invalid metadata
  fails closed. Successful pin updates retire keys whose stored values are
  empty or absent in that same resourceVersion-fenced update, allowing a later
  ordinary value under the new schema. Populated keys retain protection.
  Before the first pin, the API may retire a protected key only when a readable
  ordinary schema and an explicit different non-empty replacement prove the
  stored ambiguous value has been replaced. Unchanged/marker values stay protected.

- A snapshot saved before v0.7.0 has no template origin, so the panel offers no
  quick action or metric for its server. When the installed template still has
  the pinned content, `adoptSnapshotOrigin` replaces the record with one that
  carries the origin. The revision and the running game stay as they are. A
  module from a verified source waits for its proof. A server on older content
  gets its origin with the next rollout. The same path writes a missing snapshot
  again, but only from installed content that hashes to the pin.

- `GameServer.spec.templateRollout.policy` defaults to Automatic; OnRequest
  admits only `requestedRevision == status.templateRevision.desired`. Initial
  provisioning/baseline uses the installed content once admission succeeds. No fleet scheduler,
  canary or maintenance-window controller is implied.
- First-pin initialization uses shared ownership and a checked metadata update.
  A configured game worker policy or a template with `requiredNodeArchitecture`
  requires the existing workload to drain before the first pin takes effect.
  For an architecture requirement, the rollout owner records `architectureDrain`
  at admission so a controller restart continues the same operation. Other
  baselines can keep running. Their StatefulSet UID and render-input fingerprint
  preserve the existing Pod template byte-for-byte, including API
  defaults/admission fields, while those inputs are unchanged. A real workload
  input change, replaced StatefulSet or observed stopped drain allows revision
  stamping. An existing unannotated Pod never receives inferred provenance.
  New servers pin before first rendering. Existing lifecycle owners defer both.
- Complete template Name/spec content is SHA256-addressed in immutable owned
  ConfigMaps (900 KiB maximum). The effective annotation is authoritative; status
  is reconstructible. A missing/foreign/mutable/corrupt pin fails closed.
- The operator tracks each declared permission and each delegable quick action
  in the effective revision. A template controlled solely by a named Module
  with a UID can supply `quick:<action-id>` permissions even without
  `spec.serverAccess`. A manual copy gets no generated permissions. A primary
  administrator must publish each quick action before it can be delegated.
  When a definition changes or disappears, the operator records its departure
  in an immutable server-owned ConfigMap and publishes the history reference
  with the revision. Rolling back cannot revive that earlier approval.
  Unchanged actions keep their existing history.
- All GameServer config, version/image, init, storage, agent, networking and
  workload calculations use the effective snapshot. Restic backup resolves the
  pin after shared ownership, restore resolves its owned target pin, and default
  capture filters use pinned ports. CSI restore planning persists a Restore-owned
  source snapshot and copies it to the new server before startup permission.
  The operator checks the source UID and generation, installation UID and
  generation and any effective revision before provisioning a panel restore.
  The creator becomes owner. Capture and node diagnostics start off. The new
  server gets separately authorized schedule and destination pins. Content
  uses the reviewed ID list or a new pack request without a source backup
  request. Remove superseded raw overrides before planning Secret copies.
  Refuse ambiguous launch arguments or legacy-only selections. Check the
  persisted content digest, immutable template and copy plan on retries,
  including after the original server disappears.
- Rollout extends the shared operation owner: no admission during backup,
  restore or wipe; old effective graceful stop and live observed Pod drain precede
  a checked pin update. The owner survives restart and catalog changes, releasing
  after the matching new Pod is observed or a suspended zero-replica template is
  observed. Startup health remains independent. Per-server power intent survives.
- A token-matched `gameplane.local/cancel-template-rollout` cancels a held Rollout
  after predecessor worker/quiesce recovery, even if its target snapshot is missing.
  Checked workload/owner release retains the current pin and power intent; no
  assumption is made that the workload stopped. Cancellation sets OnRequest,
  clears the request, and blocks that digest until the annotation is removed.
  CSI restore target cleanup is finalized before creation; target identity is
  bound before template/ref copying. Failed cleanup clears a pending unpinned
  template plan while retaining suspension and the guard until workload drain.
- Desired/effective/running digests are distinct. Running requires the owned
  StatefulSet/Pod chain and a running game container; legacy or stopped Pods do
  not claim the desired revision. TemplateUpdatePending has RevisionAvailable,
  OperationInProgress, AdoptingRevision, RolloutCanceled, RevisionCurrent and TemplateUnavailable
  reasons, included in the generated condition translation reference.
- Obsolete snapshots are pruned only after old workload drain and replacement
  observation. PVCs are retained; data compatibility and runtime/data rollback
  remain administrator responsibilities. See `docs/template-rollouts.md`.

## Non-goals / boundaries

Tailscale tags are normalized and syntax-checked before tunnel Deployment creation.
Invalid tags remove a previous Deployment and report `TunnelReady=False` with
`InvalidTailscaleTags`, naming the configuration field to correct. Correcting
the tags permits normal creation again; denied provider authorization never
falls back to an untagged identity.

Playit Pod readiness uses the wrapper's `/healthz` endpoint because the pinned
provider cannot confirm a live relay connection. This never promotes
`TunnelReady` to True: relay evidence stays Unknown, or AwaitingAddress before
assignment. Existing frp Deployments receive `GAMESERVER_UID`, current probes
and Recreate strategy automatically on reconciliation after an operator upgrade.

The operator **does not** handle:
- User authentication or authorization (RBAC is Kubernetes role-based, not application-level).
- REST API, WebSocket, or dashboard concerns (the API server, not the operator, owns the UX layer).
- Module source credential management beyond reading Secrets passed by the API (credentials are user-supplied via the API and stored as Secrets; the operator only reads them).

**House rule — "the operator is authoritative":** All business logic flows through the reconcilers. The API server writes CRs and watches status; it does **not** embed reconciliation logic. A user deleting a GameServer via `kubectl delete gameserver <name>` must trigger identical cleanup as a dashboard delete, because both routes lead to CRD deletion and the operator's cleanup — GameServer's child objects (StatefulSet, Service, PVC, etc.) are reclaimed via ownerReference garbage collection, not a finalizer (see "Finalizers" below for the CRDs whose operator controllers use one: Module, Backup, Restore and NetworkCapture; the DNS hub also sets one on DNSRecordSet). Changes that bypass the CRD (e.g., direct edits to StatefulSets) are not supported — the operator's next reconcile will overwrite them.

## Directory & package layout

```
operator/
├── cmd/main.go
│   Entry point; parses CLI flags (metrics/probe addresses, image refs, certificate paths,
│   CIDR allowlists), constructs manager and controller-runtime objects, starts reconcilers.
│
├── cmd/addon-installer/main.go, internal/addoninstall/
│   The add-on installer (spec 058), a program and image of its own
│   (`Dockerfile.addon-installer`): runs Helm on the packaged add-on charts for
│   requests the API writes to a ConfigMap. The manager imports none of it.
│   Contract: specs/058-split-helm-chart/contracts/panel-install.md. With
│   `-migrate` it runs once, as a Job of the main chart's upgrade from before the
│   split: `oldvalues.go` turns the old settings into add-on values, `migrate.go`
│   installs the add-ons and removes its own rights. A failed add-on never fails
│   the upgrade. Contract: specs/058-split-helm-chart/contracts/migration.md.
│
├── api/v1alpha1/
│   CRD type definitions (gameserver_types.go, gametemplate_types.go, backup_types.go,
│   backupschedule_types.go, restore_types.go, module_types.go, modulesource_types.go,
│   cluster_types.go, networkcapture_types.go, backupexport_types.go, dnszone_types.go, dnsrecordset_types.go, serveraccess_types.go) and generated deepcopy helpers (zz_generated.deepcopy.go).
│   Edited manually; regenerate deepcopy + YAML after any type edit.
│
├── config/
│   ├── crd/              Generated CRD YAML (12 kinds). Do not hand-edit.
│   ├── rbac/             role.yaml is generated (do not hand-edit). The other files (ServiceAccount, bindings,
│   │                     role_namespace.yaml, role_secrets.yaml) are hand-maintained.
│   ├── manager/          Manager Deployment (kustomize).
│   └── samples/          Sample GameServer, GameTemplate, Backup, etc. CRs for testing.
│
├── internal/
│   ├── controller/       Reconciler implementations (11 controllers + co-located envtest).
│   │   ├── gameserver_controller.go        Reconciles GameServer → StatefulSet+Service+PVC
│   │   ├── gameserver_*.go                 Split concerns: config, modcreds, rcon, restart,
│   │   │                                   wipe, version, stop_attach, node, status, extravolumes
│   │   ├── gametemplate_controller.go      Maintains template.status.inUseCount
│   │   ├── backup_controller.go            Drives Backup → restic Job + quiesce orchestration
│   │   ├── backup_repo_access.go           Repository access for every restic pod: S3/B2/Azure credential env vars from the destination Secret; for sftp: the agent SSH helper (init container, PATH, ssh-privatekey/known_hosts mount)
│   │   ├── backup_volumesnapshot.go        CSI snapshot tracking for backup strategy
│   │   ├── backupschedule_controller.go    Cron scheduler + retention trimming
│   │   ├── restore_controller.go           Drives Restore → restic Job with GameServer suspend
│   │   ├── restore_volumesnapshot.go       Snapshot recovery for restore strategy
│   │   ├── modulesource_controller.go      Indexes module sources, refreshes catalog
│   │   ├── module_controller.go            Pulls OCI bundle, verifies signature, creates GameTemplate, publishes module translations
│   │   ├── module_locales.go               Validates module translations, writes the <template>-locales ConfigMap, LocalesValid condition + events
│   │   ├── cluster_controller.go           Health checks remote clusters via kubeconfig
│   │   ├── networkcapture_controller.go    Drives NetworkCapture → sidecar injection + retention/expiry
│   │   ├── access_*.go, server_rbac.go     Identity pins for panel requests, permission history, per-server RBAC objects
│   │   ├── module_access_proof.go          Records which verified bundle produced a GameTemplate
│   │   ├── agent_certs.go                  Generates per-GameServer agent mTLS certs
│   │   ├── agent_rbac.go                   Creates per-GameServer ServiceAccount + Role
│   │   ├── metrics.go                      Prometheus collectors for GameServer/Backup phases
│   │   ├── metrics_fleet.go                Per-server, Restore, Cluster, BackupSchedule and build info collectors
│   │   ├── retention.go                    Backup retention logic (keep-daily, keep-hourly, etc.)
│   │   ├── restic_summary.go               Parses restic JSON output from container logs
│   │   ├── semver.go                       Semantic versioning helpers
│   │   ├── gameserver_condition_args.go    conditionArgs derivation and localized-reason arguments (GameServer status)
│   │   ├── helpers.go                      Utility functions shared across reconcilers
│   │   ├── backupexport_controller.go      BackupExport download workers
│   │   ├── restore_recovery_point_cleanup.go Forgets expired pre-restore recovery points
│   │   ├── lifecycle_operation.go          Shared lifecycle owner for backup, restore and wipe
│   │   └── *_envtest_test.go               Co-located integration tests (envtest tier)
│   │
│   ├── agent/
│   │   Typed HTTP client for operator → agent mTLS calls during backup quiesce.
│   │   Builds TLS config from certificate paths; disabled when no mTLS material configured.
│   │
│   ├── modsrc/
│   │   Module source fetchers (bundle.go, dir.go, git.go, http.go, local.go, oci.go, upload.go).
│   │   Parses module.yaml and builds ModuleEntry; the generic fetch half (git, HTTP archive,
│   │   local directory, OCI listing, directory scan and digests) lives in `bundlefetch/source`,
│   │   so modsrc is a thin adapter. ForSource routes each source type to its impl.
│   │
│   ├── oci/
│   │   Secret-based registry credentials (`CredentialFromSecret`, auth.go) for `bundlefetch/oci`,
│   │   which holds the OCI client.
│   │
│   ├── verify/
│   │   ModuleSource adapter over `bundlefetch/verify` (`Build`: reads spec.verify, the key Secret
│   │   and the pull Secret); returns the Verifier interface; operator refuses unsigned bundles
│   │   if spec.verify declared.
│   │
│   └── secretscope/
│       The namespaces whose Secrets the manager caches.
│
├── kubeconfig/
│   Loads and checks remote-cluster kubeconfigs.
│
└── hack/condition-ids/
    Generates the condition.* translation ids.
```

## Custom Resource Definitions

Twelve CRD kinds under `gameplane.local/v1alpha1` (`BackupExport` added by spec 041; `DNSZone` and `DNSRecordSet` added by spec 046):

### Cluster-scoped (5)

| Kind | File | Purpose |
|------|------|---------|
| **GameTemplate** | `gametemplate_types.go` | Reusable blueprint for a game server (image, ports, probes, RCON protocol, mod loaders, etc.). Cluster-wide catalog; instances are created via GameServer references. `spec.serverAccess` (`serveraccess_types.go`) optionally declares template permissions and server roles. Status tracks in-use count and the `LocalesValid` condition (module translations). |
| **Module** | `module_types.go` | User request to pull and install a module (OCI bundle) from a ModuleSource. Creates a child GameTemplate on success; delete cascades to the template via owner reference. |
| **ModuleSource** | `modulesource_types.go` | Registry of module bundles (OCI, git, HTTP, local, or upload). Declares source location, refresh interval, optional credentials Secret, and optional cosign verification policy. Status lists available modules. |
| **Cluster** | `cluster_types.go` | Metadata for a remote Kubernetes cluster (displayName, kubeconfig Secret ref, optional agent gateway). Cluster-scoped so multiple control planes can discover each other. Status tracks health (Unknown/Healthy/Unhealthy), lastCheckTime, conditions. |
| **DNSZone** | `dnszone_types.go` | Cluster-scoped zone Gameplane may publish DNS records into. The DNS hub (`GameplanePanel/dns`) reconciles it; the API creates it for an administrator (spec 046). |

### Namespaced (7)

| Kind | File | Purpose |
|------|------|---------|
| **GameServer** | `gameserver_types.go` | Instance of a game server (always a single StatefulSet replica; there is no replica-count field). References a GameTemplate for defaults via `spec.templateRef`, **immutable after creation** (a repointed template would leave the StatefulSet wedged instead of switching cleanly — delete and recreate the GameServer instead); Spec declares suspend flag, stop grace period, module customizations, inline backup policy, **optional capture configuration**. Status tracks phase (Pending/Starting/Running/Stopping/Suspended/Failed — `derivePhase` never assigns `Stopped`, see the "Status phases" note under GameServerReconciler), pod readiness, agent heartbeat, **capture sidecar readiness and active capture**. |
| **Backup** | `backup_types.go` | One-shot backup of a GameServer's data. Spec declares gameServer ref, optional quiesce preferences, strategy (restic or volume snapshot). Status tracks phase (Pending/Running/Succeeded/Failed), snapshot ID, restic output summary. |
| **BackupSchedule** | `backupschedule_types.go` | Recurring backup schedule for a GameServer. Spec declares cron expression, retention rules (keep-daily, keep-weekly, keep-monthly, keep-yearly), optional suspend. Status reports next firing time, last fire time, retention condition. |
| **Restore** | `restore_types.go` | One-shot restore of a Backup into a GameServer (typically a fresh copy). Spec refs the source Backup and target GameServer. `RestorePhase` declares Pending/Suspending/Running/Resuming/Succeeded/Failed, but the controller only ever assigns Pending/Suspending/Running/Succeeded/Failed — it clears the GameServer's suspend flag and sets Succeeded in the same pass, with no intermediate Resuming (`RestorePhaseResuming` is declared but never written; see F-260). Coordinates suspend → restic restore Job → resume. Spec 041 adds an upload source: `spec.upload` replaces `spec.backupRef` (exactly one of the two, CEL-enforced; the source cannot change after creation). Upload restores also use the phases `Receiving` and `AwaitingConfirmation`; backupRef restores never enter them. See "Restore from an uploaded archive" under RestoreReconciler. |
| **BackupExport** | `backupexport_types.go` | One download of a restic Backup as a `.tar.gz` or `.zip` archive (spec 041). Created by the API, short name `bkx`. Spec is immutable: `backupRef` (same namespace), `backupUID` (pins the Backup identity), `format` (`tar.gz` or `zip`), optional `ttlSeconds` (60 to 86400). Status tracks phase (Pending/Ready/Completed/Failed/Expired), `serviceName` the API dials, `snapshotID`, start and completion times, `bytesSent`, and a message on Failed or Expired. See "BackupExportReconciler". |
| **NetworkCapture** | `networkcapture_types.go` | Opt-in packet-capture session for a GameServer. Spec declares gameServer ref, optional pcap filter, max duration, max file size, and optional TTL. Status tracks phase (Pending/Running/Completed/Failed/Expired), start/completion times, packet/byte counts, and error messages. Owned by its parent GameServer via ownerReferences. |
| **DNSRecordSet** | `dnsrecordset_types.go` | Desired DNS records of one owner and their publication state. The operator creates, updates and deletes GameServer record sets, owned by the GameServer; the DNS hub publishes them (spec 046). |

**Verification:** CRD YAML in `config/crd/` generated from types via `make manifests`. All 12 kinds present and scopes correct (verified against `gameplane.local_*.yaml` files): 5 cluster-scoped (GameTemplate, Module, ModuleSource, Cluster, DNSZone) + 7 namespaced (GameServer, Backup, BackupSchedule, Restore, NetworkCapture, BackupExport, DNSRecordSet).

## Reconcilers

### Auxiliary resource reservations

Install flags `--agent-resources`, `--sentinel-resources`, `--tunnel-resources`
and `--backup-resources` accept complete JSON ResourceRequirements objects.
Absent flags use requests of 25m/64Mi for agent/config-init, 25m/32Mi for sentinel,
25m/64Mi for each tunnel provider, and 100m/128Mi for Restic backup/init/restore.
No new limits are set. Forget/prune retains 50m/128Mi and its existing 512Mi
memory limit when no override is configured. Explicit `{}` clears defaults.
Builders deep-copy resource maps. Template agent requests/limits, when declared,
replace install agent defaults; image-only overrides keep those defaults.
For the game container, each GameServer request or limit overrides the matching
resource in the template. Omitted quantities retain the template value. The
operator rejects effective requests above their limits. The optional
`--game-workload-policy` JSON flag (`operator.gameWorkloadPolicy` in Helm)
bounds CPU requests and requires a memory reservation and ceiling. It adds
the configured game worker selector and exact NoSchedule toleration and
rejects conflicting selectors or broader tolerations. These checks run for
direct and stored GameServers and before template revision adoption. An
explicit suspend on a rejected configuration gracefully drains an existing
owned StatefulSet using its pinned template, subject to lifecycle ownership.
A legacy workload without a pin uses its Kubernetes termination grace.
Only the StatefulSet replica count can change. For a suspended Hostport server,
the operator also removes its owned wake listener to release the endpoint.
Correct the reported policy violation before starting or rolling out the game.

`GameTemplate.spec.requiredNodeArchitecture` adds a `kubernetes.io/arch`
selector to the game Pod and its Hostport wake sentinel. The requirement covers
every version and GameServer image override. Server selectors and affinity
still apply. An explicit architecture selector or worker pool that contradicts
the template fails placement validation before the operator adopts it.

Restic restore, wipe, and stopped-server backup Jobs can be the first Pods to
mount a game volume. For a missing or unbound claim they inherit the game's
placement, including server selectors, tolerations, worker pool and affinity.
This also applies to older templates that rely on a GameServer selector to
choose amd64 workers. Once all mounted claims are bound, recovery can use the
existing volume topology. Restic restore and wipe Jobs tolerate the current
game pool taint and any exact `key=value` entries the administrator added to
`operator.gameWorkloadPolicy.recoveryPools`. Each toleration uses `Equal`
and `NoSchedule`. The bound PVs supply the topology. A prepared backup worker
retains its observed source tolerations, and a backup of a running game uses
its source node. For an archive upload restore with bound targets and required
PV node affinity, the receiver and copy Pods use the same pool tolerations so
the staging claim and the restored files can share a worker.

When a worker policy or architecture requirement takes over a legacy StatefulSet,
a Rollout owner keeps its Pod template intact until the StatefulSet observes zero replicas
and the old Pod and world-volume writers have gone. A running game with
a verified Pod revision uses its own saved stop sequence. An unversioned
Pod uses its existing Kubernetes termination grace. The operator then
starts the policy-compliant template according to the server's power intent.
Chart placement and optional PDBs are documented in
[`docs/production-placement.md`](../docs/production-placement.md).

Primary reconcilers register with the manager in `cmd/main.go` and handle CRD lifecycle:

### GameServerReconciler
- **Tailscale forwarding (#722):** the tunnel receives advertised `name:port:protocol` mappings and forwards only to `<server>.<namespace>.svc` through embedded tsnet. Its Deployment uses Recreate and a per-Pod EmptyDir for identity across container restarts. `/readyz` on 8091 requires an online tailnet identity and every TCP/UDP listener. TunnelReady additionally requires the forwarding probe, current Deployment observedGeneration and an updated ready replica; unsupported protocols report UnsupportedProtocol. Tailscale endpoints are withheld while not ready. Pod replacement requires a reusable auth key and an available MagicDNS hostname. No extra privileges or Kubernetes RBAC are added.
- **Responsibility:** Reconcile GameServer → StatefulSet, Service, Config ConfigMap, PVC, NetworkPolicy.
- **Name check and rejected resources:** before creating any child resource, a GameServer whose name cannot name its `<name>-agent` Service (not a DNS-1035 label, for example `7d2d`, or longer than 57 characters) reports Failed with the reason on the Ready condition and creates nothing. Any reconcile step that the apiserver rejects as invalid (422) is also recorded as Ready=False/Failed with the apiserver's message, so the server does not stay Pending with the error only in the operator log; conflicts and other transient errors do not change the phase.
- **Template recovery:** A missing template reports Failed and retries every 15 seconds. Template creation or spec changes enqueue referencing servers immediately, so a GameServer applied before its Module/template recovers without a manual edit; template status updates do not enqueue servers.
- **Child ownership under Spec 039.** The operator sets a controller reference on creation. For an existing StatefulSet, Service, NetworkPolicy, sentinel Deployment, inline BackupSchedule, DNSRecordSet or volume claim, the sole controller must be the current GameServer in that namespace. The API version, kind, name and UID must match. An additional owner, passive reference, predecessor UID or deletion in progress blocks reuse. Workloads owned before the upgrade keep their template baseline. Investigate collisions using `metadata.uid`, `metadata.ownerReferences` and `metadata.deletionTimestamp` on the live resources. The explicit data reattachment procedure below applies only to a retained primary PVC.
- **Endpoint status.** A Service event must identify the current Service UID and namespace. A game Pod must trace to the current StatefulSet. A wake Pod must trace through its ReplicaSet to the current sentinel Deployment. Hostport can record the last node of a draining game Pod with that ownership proof. Older or unrelated Pods can delay a handoff while they drain. They cannot supply node addresses, scheduling messages or readiness.
- **Key functions:**
  - **PVC StorageClass selection** — apply precedence chain at PVC creation time (only):
    - Chain: GameServer.Spec.Storage.StorageClassName (explicit override) > GameTemplate.Spec.Storage.StorageClassName (template default) > operator `--game-data-storage-class` flag (install-time default) > nil (cluster default)
    - Applied on creation only at three sites: reconcilePVC (game data volume), reconcileExtraPVCs (user-supplied extra volumes), reconcileModPVC (mod-install cache). Once a PVC exists, its `spec.storageClassName` is never mutated — PVCs are immutable per Kubernetes rules, so later changes to the flag affect only new servers.
    - Empty flag value is a strict no-op — preserves pre-feature behavior (all three sources nil → cluster default).
    - Error handling: `checkPVCProvisioningFailure` detects missing StorageClass and surfaces it as Ready condition False, reason `PVCProvisioningFailed`, with message naming the class — leaves GameServer in phase Pending (not Failed, so it is recoverable once an admin creates the StorageClass).
    - Requires `storage.k8s.io/storageclasses` get/list permission (on each reconcile to verify existence).
  - Pod spec assembly: inject agent sidecar (image + pull policy + env), mount agent certs + logs volume. The template's capabilities, `players.query` included, reach the agent unchanged in the `GAMEPLANE_CAPABILITIES` JSON env (`resolveCapabilities`); a change rolls the StatefulSet like any other template change.
  - **Player counts and idle sleep:** the operator reads only `status.agent.playersOnline`, whatever the agent's source (console list or `players.query`). A count of 0 starts the idle clock; an absent count (a failed or missing query) clears it and keeps the server awake, so a query that stops answering can never sleep a server. E2E: `TestGameServer_A2SPlayerCountDrivesIdle` (template configuration → injection → heartbeat → idle eligibility, with a nonzero count, a real zero and a failed query).
  - Config & credentials: render game startup config (template vars, port mappings, mod credentials).
  - RCON integration: create agent RBAC, mTLS certs; expose RCON port if template declares it.
  - Graceful stop: if template has Lifecycle.Stop sequence, orchestrate via agent before scaling down. `spec.stopGracePeriodSeconds` bounds only this wait; it does nothing on a node drain or preemption, which never run the sequence.
  - Shutdown grace period (`gameTerminationGracePeriod`): the pod's `terminationGracePeriodSeconds` is `GameServer.spec.terminationGracePeriodSeconds`, else the template's, else unset (the Kubernetes default of 30s). It is written only when the workload is new or starts from zero replicas, like the security settings, and `baselineRenderInputs` leaves the server's value out, so saving one never restarts a running game. E2E: `TestGameServer_ShutdownGraceLetsSaveFinishOnEviction`.
  - Node affinity: honor spec.nodeSelector and spec.affinity preferences.
  - Ingress NetworkPolicy: enforce per-template advertised ports, admit CIDRs from `--game-ingress-from-cidr` and in-cluster pods from `--game-ingress-from-selector`.
  - Tunnel NetworkPolicies (`reconcileTunnelNetworkPolicy`). Without `--restrict-tunnel-egress` (compatibility mode, `legacyTunnelEgress`), the relay gets three egress rules: DNS (UDP/TCP 53) to any destination; its provider's ports (frp `serverPort`, default 7000; Tailscale TCP 443 and UDP 41641; playit every port) to `0.0.0.0/0` and `::/0` minus `--tunnel-egress-except-cidr` (default 10/8, 172.16/12, 192.168/16, 169.254/16, fc00::/7, fe80::/10; IPv4 and IPv6 entries go to their own block), plus each `--tunnel-egress-allow-cidr` and a frp `serverAddr` written as an IP (/32 or /128; never loopback, link-local, multicast or unspecified); and the advertised ports to its own game or waker pods only. Playit relay pods carry `gameplane.local/tunnel-provider: playit`, which the chart's `allow-playit-tunnel-to-apiserver` policy selects for address publication. With `--restrict-tunnel-egress`, a server's tunnel gets egress to its own game or waker and the backend gets the matching ingress from that tunnel. Both rules select only the same namespace, server instance and advertised port/protocol. The chart covers DNS and administrators supply provider egress.
  - Probe NetworkPolicy (`probe_policy.go`): with `--probe-ingress-policy`, reconcile an owned `<gs>-probes` policy admitting `--probe-ingress-from-cidr` to exactly the ports the game container's tcpSocket, httpGet (no `host`) and grpc liveness, readiness and startup probes use; named ports stay named. Exec probes need no network. With the flag off, no network probe, or no CIDRs, delete the policy if the GameServer controls it (a rule with no ports would admit every port). Replaces the chart's catch-all `allow-kubelet-probes` rule.
  - **Environment sources.** Before projecting a workload, `validateEnvSources` repeats the ownership and purpose checks on server inputs, template inputs, the selected catalog version or custom loader and the applied modpack's fixed environment through the live API reader. Secret and ConfigMap references require a sole GameServer owner in the same namespace with the same API group, version, name and UID. Reject terminating objects. A generated credential, panel or infrastructure Secret, external console grant, provider credential, backup destination or tunnel credential cannot supply a raw environment input. The operator takes the SFTP host key Secret's name from the presence record of the SFTP add-on, while that add-on is installed. The operator does not need the host key itself.
  - **Mod portals.** Each `credentialsSecretRef` names an independent namespace Secret for one provider. A missing optional Secret permits an anonymous download. A conflicting purpose or owner blocks credential projection. The agent, sentinel and tunnel service accounts, Roles and RoleBindings are checked for exclusive controller ownership before updates. Private resource cleanup uses the verified UID and resource version.
  - Sentinel NetworkPolicies: a server is isolated (`sentinelIsolated`) when its template advertises any port or sets `GameTemplate.spec.sentinelIsolation: true`. The sentinel Deployment takes the label at once; a running game StatefulSet keeps its current label until it starts from zero replicas unless the template opts in explicitly, so the default restarts no game. When isolated, reconcile owned `<gs>-sentinel-ingress` and `<gs>-sentinel-egress` policies joining only the same namespace/server instance on advertised protocol/port tuples. An opted-in template with zero advertised ports revokes its owned game-ingress and sentinel policies plus public/game-direct Services through uncached, UID/resourceVersion-guarded cleanup before reporting actionable `Ready=False`; it creates no workloads or unrestricted grants, preserves foreign resources and the agent Service, and reports the failure even when cleanup needs a retry. Set `gameplane.local/sentinel-isolation=true` on both pod templates, without changing immutable workload selectors. On opt-out, roll the labels off both workloads and retain the per-server grants until uncached reads confirm both controllers observed the unlabeled templates and completed their rollouts, and neither game nor sentinel pods still carry the label. Settled opt-outs first probe cached sentinel policies and skip live rollout reads when no owned grants exist. The owned NetworkPolicy watch must remain enabled: delayed cache visibility enqueues another cleanup pass. The matching chart excludes opted-in sources and destinations from legacy grants; other policies remain additive.
  - **Generated resources.** The operator creates `<gs>-config`, `<gs>-files`, `<gs>-rcon`, `<gs>-curseforge-key` and `<gs>-agent-tls`. Reuse, updates and cleanup require the same sole GameServer controller and the intended credential purpose. A second owner, deletion in progress, incorrect Secret type, secondary use, service label or external console grant prevents reuse. The CurseForge copy must retain its copy label. Warning events `RCONSecretNotOwned` and `AgentTLSSecretNotOwned` contain no credentials. Private cleanup guards against a replacement between read and delete. The `<gs>-auto` schedule needs the same sole controller to update or run as a generated job. A passive GameServer reference cannot turn it into an independent schedule. Wipe cleanup carries the verified Job UID as a delete precondition. A foreign Job cannot acknowledge a pending wipe or resume its server.
  - **RCON.** For every explicit `rcon.passwordSecretRef`, including `<gs>-rcon`, the operator checks `gameplane.local/rcon-server-<GameServer UID>: <key>` on the Secret in the workload namespace. It checks the exact recipient, key and ownership from metadata, then reads the same UID and resource version to verify the Secret type. An external Secret may be unowned, or may have the server as its sole owner under the generated name. Installed modules and pinned revisions use the same rule. The external Secret stays untouched. Without a reference or managed password file the operator generates the password unless the user set a field that exports `rcon.passwordEnv`. In that case `<gs>-rcon` holds the supplied value and the annotation `gameplane.local/rcon-password-source: config`. A field default never replaces a generated password. Clearing the supplied password generates a fresh one.
  - **Data claim adoption.** `reconcilePVC` creates a missing `<gs>-data` claim or reuses a live claim controlled solely by the current GameServer. To reattach retained data, verify the claim and intended server, then follow [Re-attach retained data](../docs/operator-operations.md#re-attach-retained-data). Only an ownerless primary claim with `gameplane.local/reattach-to` equal to the server name can be adopted. The operator records `DataClaimReattached` on success. Refusal leaves the claim untouched and reports `Pending`, `Ready=False` and `DataClaimNotOwned`. The operator checks again after 15 seconds. CSI-created servers also use `snapshotTargetClaim` to verify the expected source and recorded claim identity. See `gameserver_dataclaim_envtest_test.go`, `gameserver_children_test.go` and `restore_snapshot_claim_test.go`.
  - **Conflict requeue:** When reconcileStatefulSet or reconcileWipe encounters an apierrors.IsConflict error (concurrent update races), requeue without error logging — conflicts are expected and transient. Idle-transition and restart-acknowledgment conflicts, including wrapped errors, also return before logging and retry after one second with fresh state. Other errors retain their identity, error logging and controller-runtime backoff. The Module, NetworkCapture, Backup and BackupExport reconcilers apply the conflict rule to every error they return, via `requeueOnConflict` (`conflict.go`).
  - **Load-balancer class (`spec.networking.loadBalancerClass`):** honored only when `expose` is `LoadBalancer`. Kubernetes accepts a Service's `spec.loadBalancerClass` only as the Service becomes a LoadBalancer and rejects any later change, including adding one to a LoadBalancer Service that has none, so `reconcileService` sets the class only on that transition (a new Service, or one changing type to LoadBalancer). Before that, `replaceServiceForClassChange` deletes a GameServer-controlled LoadBalancer Service whose class differs from the requested one, or which has none, with the checked UID as a delete precondition, and returns `errServiceReplaced`; while the old Service is terminating (its load-balancer finalizer can hold it) it returns the same without deleting again. `Reconcile` treats `errServiceReplaced` as a pending networking change, not a failure: the rest of the pass (replicas and the StatefulSet, so Stop works; status) still runs, and the pass requeues after `serviceReplaceRetry` until the next reconcile creates the Service with the new class. The replacement gets a new cluster IP and usually a new external address. An unset class never replaces a Service, so a class set by something else (an admission policy, an older operator) is kept, and a Service the GameServer doesn't control is never deleted. Validation matches Kubernetes' qualified-name rule (a prefix of at most 253 characters and a name part of at most 63, so at most 317 in all), so a rejected class can't delete a working Service and then fail to create its replacement. The dashboard's Networking settings edit the class (**Load balancer class**). Tests: `TestReplaceServiceForClassChange*` (`gameserver_lbclass_test.go`), `TestGameServer_LoadBalancerClass*` and `TestGameServer_StopWhileTheServiceIsReplaced` (envtest), `TestGameServer_LoadBalancerClassReplacesTheService` and `TestCRD_Validation_LoadBalancerClassNameLength` (E2E).
  - **Port pools (`gameserver_portpool.go`, spec 036):** `--port-pool=<pool>=<first>-<last>` defines a range of Service ports on one shared endpoint and `--port-pool-template=<template>=<pool>` makes a template's servers draw from it (Helm `operator.portPools`). Each server has an active record `gameplane.local/pool-ports` (`<pool>:<name>=<port>/<protocol>,...`, every advertised port of the effective revision, overrides included), which its main Service and relays publish, and a pending record `gameplane.local/pool-ports-pending` reserved for a rollout. Both are reservations, per (protocol, port), read from every other server, terminating ones included, never from their templates; so are the ports of every other server's main Service, which is labeled `gameplane.local/port-pool=<pool>` (`publishedPoolPorts`), so a record that moves frees its old ports only once the Service moves off them. Records match the demand by port name, not position. `reconcilePoolPorts` runs before the tunnel and the Service, under a reconciler mutex with an uncached list (`planPoolPorts`): it keeps an active record that publishes exactly the demand and no older server's record contests (the range isn't checked, so a shrunk pool keeps existing ports and reports `AllocatedOutsideRange`); refuses an override `servicePort` another server's record holds, whatever the ages; otherwise allocates one contiguous in-range block avoiding every other record and the server's own fixed ports, at the old first pooled port when it fits, else the lowest. Without a plan, an uncontested active record that still names the effective ports stays in effect and published (`ChangePending` or `ServicePortConflict`); otherwise it is removed, the main Service deleted before the tunnel steps and the status endpoints cleared, relay endpoints included (`PoolExhausted` or `ServicePortConflictUnpublished`). Two of a server's own fixed ports on one (protocol, port) are a conflict too; a template that advertises no ports is treated as outside its pool; a record repeating a name or a (protocol, port) is malformed and reads as none. The Service, with its selectors, is reconciled whenever a record is in effect, so sleep and wake keep working. These reasons and `RolloutPending`/`RolloutPortConflict` requeue in 30 seconds. `reconcileTemplateRevision` calls `reservePoolPortsForRollout` before admitting a rollout and again before switching the revision: a target the active record doesn't fit gets its plan written as the pending record first; without one the rollout isn't admitted and the server keeps its revision (the reason is held in `poolRolloutWaits` for the pass's status). After the switch the pending record becomes the active one; a pending record without a held rollout is dropped. No pool: both records and the condition removed. `svcPortsFromTemplate` publishes record > override > container port; the game-direct Service publishes container ports (the sentinel dials them); relays dial the main Service's ports (`relayBackingPorts`), and the Tailscale endpoint reports the same port. Tests: `gameserver_portpool_test.go`, E2E `TestGameServer_PortPoolAllocation` (kind pool `e2e-pool`, 31000-31005) and `TestGameServer_PortPoolServingAllocation` (`e2e-pool-serving`, 31010-31012).
  - Load-balancer address management: translate spec.networking.addressPool / .address preferences onto the Service based on the cluster's address-manager flavor (MetalLB, Cilium, or none), report assignment status via the AddressAssignment condition.
  - **Network capture foundation** (**Phase 2 Foundational**): Pre-provision a `captures` emptyDir (1 GiB) unconditionally on every game pod's StatefulSet template (required because pod.spec.volumes is immutable on running pods; a rolling restart of all existing game pods is incurred once on upgrade). Extend the `<gs>-agent` Service with a second numeric ServicePort 9091 for the capture sidecar's control endpoint. RBAC grants `pods/ephemeralcontainers` (get, patch, update) and full CRUD on `networkcaptures` in the managed namespaces, and get, list, watch cluster-wide. The capture sidecar injection as an ephemeral container is implemented: `buildCaptureEphemeralContainer` (`gameserver_controller.go`) is the single source of truth for the container spec, injected eagerly by `GameServerReconciler.reconcileCapture` when `spec.capture.enabled` is set, with `NetworkCaptureReconciler.injectCaptureContainer` as an idempotent fallback for the case where its own cache is ahead of the GameServer reconciler's write.
- **Split concerns:**
  - `gameserver_config.go`: render config files, template variable substitution. The `config-init` container copies rendered config files onto the data volume on every pod start; when the template sets `security.fsGroup`, config-init makes each file and directory it copied group-writable so a non-root game sharing that fsGroup can update them.
  - `gameserver_modcreds.go`: mount mod credentials Secrets.
  - `gameserver_rcon.go`: RCON Secrets, volume mounts and game env.
  - `gameserver_restart.go`: restart action, pod deletion.
  - `gameserver_wipe.go` / `gameserver_wipe_guard.go`: data wipe sequence. Request idempotency is token-based: the current request is acknowledged only after its Job succeeds and all live/terminating workers drain. A durable `gameplane.local/wipe-owner` guard is acquired with a resourceVersion-checked GameServer update that also sets suspend=true for pending wipes; workload creates and updates honor the live guard even after a direct start request. Before launching, the operator fences the owned StatefulSet, requires both desired and observed replica counts to be zero with observedGeneration current, and waits for game/target-mounting pods and writer Jobs to drain. Cancellation or token replacement foreground-deletes owned Jobs with UID preconditions and retains exclusion until Jobs and independently inventoried orphan/terminating worker pods disappear; a replacement then acquires the guard for its own token. That worker inventory is uncached on every pass. Workers from before Pods carried the server UID label can only be found by listing every Pod in the namespace: each operator process does that once per namespace, together with a list of its Jobs, and remembers which Jobs had such a Pod or have a Pod template without the label. A server whose wipe Job is among them lists every Pod on each pass until a list finds none; every other server lists only Pods labeled with its UID. A wipe Job whose Pod template lacks that label brings the full list back for its server at any time. A server whose UID changed while the operator still held its earlier result also gets one full list; one recreated after the operator saw the deletion uses the namespace result. Restore admission and lifecycle claims always use the full list. Success is recorded under the guard in `gameplane.local/wipe-succeeded` before foreground cleanup, so restart during drain cannot recreate the worker. Matching success clears the guard/proof, acknowledges the token, and resumes automatically in one checked update after Job and pod cleanup. Recovery of an already-acknowledged success keeps the current power intent while fencing remaining cleanup. Failure retains suspension, the guard, the DataWipe failure condition, and the Job/logs until canceled or replaced. Restore cannot acquire the volume while a wipe guard, pending request, or attributable live worker remains, even if the request annotation was removed. Active wipe and worker-drain waits poll at most every five seconds. A retained failed Job for the current guarded request drops this extra poll only after attributable workers drain; its guard, failure status and logs remain. Owned Job and GameServer watches, the ordinary status refresh and any graceful-stop deadline still apply. The Job runs as the game's user with the filesystem group the volume was last set up with (`appliedBackupRunAs`, `appliedBackupFSGroup`), so it can empty folders only the game may write on storage without fsGroup support; a game with no known user, or root, keeps 65532. It empties and verifies the existing PVC (never deleted/recreated), carries BackoffLimit 2 and no ActiveDeadlineSeconds, and labels both Job and worker pods with the server UID and request token.
  - `gameserver_version.go`: track/propagate game version. `resolveVersion` returns the catalog entry named by `spec.version` (or the default), or, when `spec.customVersion` is set, an entry resolved through the template's `spec.customVersion` rule by the shared `gameversion` module (spec 050): pattern, loader and image range checked, image from the covering range, env = the loader's env then `<versionEnv>=<version>` (applied where a catalog entry's env is), ID `<version>+<loader>`, `Custom` set. A rejected selection or a template without the rule fails the server like an unknown catalog id. A custom entry's mod volume is `cmods-<key>` and its PVC `<server>-cmods-<key>` (`key = gameversion.VolumeKey`), never sharing a name with a catalog `mods-<id>` volume; switching between catalog and custom entries keeps every mod PVC. Backup and recovery manifests record the resolved entry ID as `gameVersion`.
  - `gameserver_node.go`: the `gameplane.local/node` annotation and NodePort external IPs.
  - `gameserver_status.go`: phase computation from StatefulSet/Pod state + agent heartbeat, AddressAssignment condition.
  - `gameserver_stop_attach.go`: pod attach to the game's stdin for graceful stop commands.
  - `gameserver_extravolumes.go`: user-supplied additional volume mounts.
  - `gameserver_tunnel.go`: provision tunnel relay Deployment (frp, Tailscale, Playit providers), pass `frp.caCertificate` to the frp relay as `FRP_CA_CERTIFICATE` (absent when unset, so the relay does not check the server), mount only the active provider's credential key (items projection with Optional:true) to prevent exposure of stale keys during a direct spec provider switch.
- **Capture configuration:**
  - **Spec fields (spec.capture):**
    - `Enabled bool`: Optional flag to enable/disable the capture sidecar injection on this GameServer. When false or omitted, no sidecar is injected and the server is unchanged. When true, the operator injects the capture sidecar as an ephemeral container into the running game pod, live and without restarting the game container.
    - `NodeDiagnostic bool`: Permits the separate node capture worker for this server. Required for capture on Restricted workloads; see "Restricted workloads and node capture".
    - `RetentionSeconds *int32`: Optional per-GameServer retention override, in seconds. Used by the API as this server's default TTL when a capture request names none; when omitted, the cluster default applies. The API rejects a value above the cluster maximum.
  - **Status fields (status.capture):**
    - `Ready bool`: Whether the capture sidecar is currently running and listening on its :9091 port, able to accept new capture requests. True only when the ephemeral container has reached Running state and the sidecar has bound its listener; False before injection, during startup, if the container crashed, or if spec.capture.enabled is false.
    - `ActiveCapture *string`: Name of the NetworkCapture currently in Pending or Running phase for this GameServer, if any. Set by NetworkCaptureReconciler when transitioning a capture to Running; cleared when that capture transitions to a terminal phase (Completed, Failed, or Expired). Allows finding the in-progress capture without listing all NetworkCaptures in the namespace.
    - `LastCaptureTime *metav1.Time`: Timestamp of the most recent capture reaching a terminal phase (Completed or Failed) on this GameServer. Updated only on terminal transitions; not updated for Pending/Running/Expired transitions.
    - `SidecarRestarts int32`: Count of restarts observed for the capture ephemeral container. NOTE: Kubernetes does not restart ephemeral containers (RestartPolicy does not apply to them). This field is retained as a stable hook for future implementations and to surface any unexpected restarts via node-level mechanisms; expected to stay 0 in practice.
  - **Implementation status — Built:**
    - `captures` emptyDir (1 GiB) pre-provisioned unconditionally on every game pod's StatefulSet template (persistent across pod restarts, immutable per house rule). Volume is mounted only on the capture ephemeral container when capture is enabled; never on the agent or game container.
    - `<gs>-agent` Service extended with second numeric port "capture" on 9091.
    - The namespace Roles (chart, `config/rbac/role_namespace.yaml`) grant `pods/ephemeralcontainers` (get, patch, update) and `networkcaptures` (full CRUD) in the managed namespaces.
    - Sidecar injection as ephemeral container (conditional on spec.capture.enabled + cluster-wide `--capture-enabled` flag). Injection is live and restart-free.
    - Sidecar lifecycle reconciliation (NetworkCaptureReconciler manages Pending → Running → Completed/Failed → Expired state machine).
    - TTL-based auto-deletion (NetworkCapture transitions to Expired and is deleted once `status.completionTime + effective TTL` elapses, requeued at the exact remaining TTL rather than a blind poll; US4) — see "Retention / TTL-based expiry" under NetworkCaptureReconciler for the full mechanism, including the bounded best-effort cleanup budget that keeps a persistently unreachable sidecar from blocking the CR delete.
    - Edge cases and advanced scenarios: concurrency lock, pod-restart/eviction detection, sidecar-crash detection (US5) — see "Edge cases (Phase 7 / US5)" under NetworkCaptureReconciler.
  - **Dashboard:** starting, stopping and browsing captures is in the web app (`web/src/components/CaptureWidget.tsx`, `web/src/components/CaptureHistory.tsx`, `web/src/routes/tabs/settings/NetworkCapture.tsx`).
- **Status phases:** `GameServerPhase` declares Pending, Starting, Running, Suspended, Stopping, Stopped, Failed, but `derivePhase` (`gameserver_status.go`) only ever assigns Pending, Starting, Running, Suspended, Stopping, or Failed — `GameServerPhaseStopped` is declared on the type but never written (mirrors `RestorePhaseResuming` above; see F-260). A stopped/suspended server reads as phase Suspended, told apart from an idle sleep by the IdleAsleep condition and status.idle, not by phase.
- **Address pool & assignment:**
  - **Inputs:** spec.networking.addressPool (pool name) and spec.networking.address (explicit IP).
  - **Manager flavor:** Selected via operator CLI flag `--address-manager`, one of `metallb` | `cilium` | `none` (default). Validated at startup; invalid flavors fail the operator.
  - **Service translation per flavor:**
    - MetalLB: addressPool → `metallb.io/address-pool` annotation; address → `metallb.io/loadBalancerIPs` annotation.
    - Cilium: addressPool → `gameplane.local/lb-pool` label (Gameplane convention; admin mirrors it in `CiliumLoadBalancerIPPool.spec.serviceSelector`); address → `lbipam.cilium.io/ips` annotation.
    - None: records the request but mutates no Service metadata; operator flags the ignored preference on AddressAssignment.
  - **Managed metadata:** All address-manager-applied annotations and labels are tracked and pruned when the preference is unset, ensuring no stale metadata lingers.
  - **AddressAssignment condition:** Reports the outcome of a pool/address request with one of nine reason codes:
    - `Assigned`: request honored; address manager assigned an address (True status).
    - `AssignmentPending`: LoadBalancer Service exists but no address assigned yet (False).
    - `ServiceNotReady`: Service doesn't exist or isn't type LoadBalancer (False).
    - `IgnoredForExposureMode`: request ignored because Expose ≠ LoadBalancer (False; the request is meaningless for ClusterIP/NodePort/Hostport).
    - `InvalidAddress`: `spec.networking.address` fails `netip.ParseAddr` (False); the value is rejected before it is ever handed to the address manager, so no manager annotation or label — including the pool annotation — is written for this request.
    - `NoAddressManagerConfigured`: request recorded but no address manager in this cluster to act on it, so default-pool address will be used — explicitly reported to avoid silent misunderstanding (False).
    - `PoolNotFound`: the address manager reported the requested pool does not exist (False). Derived best-effort from Warning events on the Service (`extractAddressFailureFromEvents`), so it is not guaranteed to fire — an address manager that emits no matching event leaves the condition on `AssignmentPending`.
    - `AllocationFailed`: the address manager reported failure to allocate an address (False) — includes exhausted pools, quota failures, or other allocation errors. Same best-effort event derivation, and the same caveat, as `PoolNotFound`.
    - `AddressInUse`: the requested explicit address is already taken (False). Two sources: a direct check (`findAddressConflict`) — this path names the conflicting server in the message and takes precedence — and, failing that, the same best-effort event derivation, which catches clashes with non-Gameplane Services or hosts on the network. `findAddressConflict` considers every other GameServer that either carries the address in `status.endpoints` ("holds" it) or merely requests it via `spec.networking.address` ("requests" it), as a single candidate set resolved by ONE ordered comparison rather than two independent checks: candidates are sorted by a strict total order that ranks an actual holder ahead of a mere requester *regardless of creation order*, falling back to `(creationTimestamp, namespace, name)` only to break ties among candidates with the same hold status — and a conflict is reported iff the minimum of that sorted set sorts strictly before the server being reconciled, in which case that minimum is named (as `namespace/name` if from a different namespace). The server's own hold status is folded into the same comparison as every candidate's, which is what keeps this from reintroducing the old livelock: a requester's own reconcile ranks the actual holder first (so the requester yields), while the holder's own reconcile — computing its own hold status fresh — ranks itself first (so it never names the requester back); only a pure holder (no explicit `spec.networking.address` of its own) is exempt from ever running this comparison in the first place (see below). This guarantees *at least one* server in any contending set is told "no conflict" (breaking a livelock two independent checks could produce: a holder and an earlier-created mere-requester permanently reporting each other) and that the reported name is deterministic regardless of List's return order — it is not *exactly* one, because a pure holder is also told "no conflict" via its own early return (see below) independently of whatever the set's minimum resolves to. "Holding" is judged independently of "requesting" — a pool-assigned server with no explicit `spec.networking.address` still counts as holding the address it was assigned, and outranks any requester for that address regardless of which was created first, which is what catches the primary real-world case: a server assigned an address from a pool racing against another server that explicitly requests that same address. Such a pure holder can never itself report a conflict — its own `spec.networking.address` is empty, so it hits `findAddressConflict`'s early return before it ever lists other servers or runs this comparison — so this precedence rule cannot produce a mutual pair (a holder that *also* requests the address in spec does run the comparison and can report, but only when it is itself outranked by a different, higher-priority holder). Two discriminators keep a `status.endpoints` match from false-positiving on an address that was never a real LoadBalancer assignment: `GameServerEndpoint.TunnelProvider` is set on every tunnel-sourced endpoint that reaches `status.endpoints` through a code path that stamps it (frp, tailscale, and both the success and validation-failure branches of playit), so only a `TunnelProvider == ""` endpoint is eligible; and `endpointsFromService` falls back to `svc.Spec.ClusterIP` as `Host` when the Service has no LoadBalancer ingress yet, so a `Host` match only counts as holding when the candidate's own `spec.networking.expose` is `LoadBalancer` — this narrows but does not fully close the false-positive, since an LB-exposed candidate still awaiting ingress assignment carries its ClusterIP as `Host`, and a requested address that happened to fall inside the Service CIDR would still read as "holding" it; `GameServerEndpoint.Pool` cannot be used to close this gap, since it is stamped only for a translated pool request, not for an explicit-address request served off a real LB ingress. A candidate with a non-nil `metadata.deletionTimestamp` is excluded from the set entirely — a terminating server can no longer legitimately hold or claim an address, so letting it win the tiebreak would permanently block a live server behind one already on its way out; a non-LoadBalancer candidate is still eligible via the requests path, since it may legitimately be requesting an address it will use once re-exposed.
    - Unset (condition absent): no pool or address requested; no condition emitted.
    - Precedence when several apply: `IgnoredForExposureMode` → `InvalidAddress` → `NoAddressManagerConfigured` → direct-conflict `AddressInUse` → event-derived failure → `ServiceNotReady` → `AssignmentPending` → `Assigned`.
  - **Endpoint population:** `endpointsFromService()` populates `GameServerEndpoint.pool` only when a pool request was actually translated (outcome == Assigned and Manager supports it); never claims a pool for the ClusterIP address shown while assignment is pending, for an ignored request, or for a cluster without an address manager.
  - **Player endpoints:** `endpointsFromService` records the assigned Service address separately in `ServiceAddress`. For a LoadBalancer with ingress or a NodePort Service, `Host` prefers `spec.networking.hostname`, followed by the template default from `--template-hostname=<template>=<hostname>` (Helm `operator.templateHostnames`). Without either, LoadBalancer uses its assigned address and NodePort uses a serving node’s `ExternalIP`. An inherited hostname is used only in Service endpoints. External-dns annotations still use the explicit Service settings. Address-conflict checks use `ServiceAddress` and fall back to `Host` for older status. NodePort reports only allocated node ports and leaves `Host` empty until a player address is known. Tunnel endpoints retain their priority.
  - **status.startedAt:** while the server is Running, `status.startedAt` follows the start time of the running game container, matched by container name (`gameContainerStartedAt` in `gameserver_status.go`). Uptime therefore resets when the game container restarts inside the same pod. When that time is unavailable, `startedAt` is set once to the current time and kept. Test: `TestGameContainerStartedAt` (`gameserver_status_test.go`).
  - **conditionArgs:** `status.conditionArgs[<ConditionType>]` carries the values interpolated into the English `message` of the condition's current reason, recomputed on every `reconcileStatus` pass by `deriveConditionArgs` (`gameserver_condition_args.go`); `setPhase`, `setTunnelCredentialRefused` and `clearTunnelCredentialRefused` maintain their own entry. The `message` is unchanged. Translation ids are `condition.<type>.<reason>` (lower-cased) and are listed in `i18n/locales/en/app.json`.
  - **TunnelReady condition:** Reports tunnel pod readiness when `spec.networking.tunnel.enabled=true` (absent when disabled). Computed in `computeTunnelConditions` (`gameserver_status.go`) each pass reconcileStatus runs, with reasons `InvalidConfig`, `InvalidTailscaleTags`, `UnsupportedProtocol` (Tailscale, advertised protocols other than TCP/UDP), `RelayConnectionUnknown` (frp and playit), `AwaitingAddress` (playit), `DeploymentNotReady`, `PortNotMapped` (frp, unmapped advertised ports), `NoCredentials` (tailscale/playit missing `credentialsSecretRef`), `UnknownProvider`, and `Ready`. **Credential ownership:** `reconcileTunnel` checks that the Secret has exactly one owner matching the live GameServer, has no service, backup, provider, RCON or raw environment use and is not a generated output. Supported credential paths are the dashboard, the `PUT /servers/{name}:tunnel-credentials` API (which sets the ownerReference), or a manually-created Secret with an explicit ownerReference. A refused Secret is never mounted: `reconcileTunnel` still writes the tunnel Deployment, with no credential volume and zero replicas, so a tunnel already running with that Secret stops. It also writes `TunnelReady=False/TunnelCredentialRefused` (naming the Secret, never its data) directly from `reconcileTunnel` before `Reconcile` returns its error — this bypasses the normal `reconcileStatus` pass since Reconcile returns early on that error — The condition carries its own current `observedGeneration`, but `status.observedGeneration` is not advanced on a refused pass (the rest of status is not recomputed). Once the credential becomes acceptable (or the tunnel is no longer wanted), `reconcileTunnel` removes the refusal condition itself (`clearTunnelCredentialRefused`) before returning, so it does not linger if a later step (NetworkPolicy, Service, StatefulSet) fails; reconcileStatus then writes the real TunnelReady. FRP mappings must select unique advertised TCP or UDP service ports. The refusal message points at the dashboard/API, except when the refused Secret is the canonical `<server>-tunnel-auth` name, where the API answers 409 and the message says to fix the ownerReference or delete the Secret first.

### File-only pod (spec 040)
- **Purpose:** file access to a stopped server without starting the game. `gameserver_files.go` owns it.
- **Trigger:** the API stamps `gameplane.local/files-requested-at` (RFC 3339) on each file operation. The pod exists only while `replicas == 0`, the stamp is within `--files-idle-timeout` (default 10 minutes), and no backup, restore, wipe or lifecycle owner holds the volumes.
- **Pod:** `<gs>-files`, owned by the GameServer, labelled `app.kubernetes.io/name=gameplane-files`. Its agent runs with `--files-only` and mounts only `data`, `agent-tls` and the active mod volume. It sets no service-account token and no host ports.
- **Service:** `<gs>-agent` selects the file-only pod while it exists and is not terminating, and the game pod otherwise. `PublishNotReadyAddresses` is unchanged.
- **Start ordering (FR-013c):** `holdStartForFilesPod` deletes the file-only pod before a scale-up and holds replicas at zero while the pod object still exists. The game pod is created only after `<gs>-0` is gone, because the data volume is ReadWriteOnce.
- **No wake:** file access never writes `spec.suspend`, `idle-wake-requested` or `idle-asleep-since`.
- **RBAC:** `pods` create and delete in the managed namespace (namespace Role only).
- **Flags:** `--files-idle-timeout` (positive duration) and `--agent-max-upload-bytes` (0 keeps the agent default; passed to every agent as `--max-upload-bytes`).
- **Agent chown (SFTP `chown`/`chgrp`):** outside the restricted workload profile, when the game container runs as a positive `runAsUser`, the agent of the game pod and of the file-only pod gets `--chown-uid` (and `--chown-gid` from `runAsGroup`, else `fsGroup`), the `CHOWN` capability and command `/agent-chown` (`withAgentChown`, `gameserver_files.go`). The game pod takes the ids from the game container it keeps until the next start (`applyAgentChown` after the security restore), so saving a security override never rewrites a running pod. Under the restricted profile the agent is unchanged and chown answers 501.
- **Agent identity:** the agent runs as uid and gid `agentID` (643143, "gameplane" in leet) in the game pod and the file-only pod, no game's user (`buildAgentContainer`). A running workload keeps the agent user it was started with (the agent's prior ids are restored when there is no security refresh), so an operator upgrade never restarts a running game; agents started before ran as 65532.
- **Owner hand-over:** with chown on, the agent hands entries owned by an agent id (65532, 643143) to `--chown-uid` at each start (agent `files.HandOver`). When a start applies a new game `runAsUser` (security refresh, the prior template's game uid differs), the agent also gets `--chown-from-uid=<old uid>` (`applyAgentOwnerMove`), and later templates keep the flag (a later uid change adds its own; a flag naming the new uid is dropped), so a hand-over cut short by a stop finishes at a later start and a running workload's template is unchanged. While the agent carries a `--chown-from-uid` flag, a start also puts an `agent-owner-move` init container first (`applyAgentOwnerMoveInit`): the agent image and command, security context and mounts, with `--hand-over-only` and the agent's `--data-root`, `--chown-uid`, `--chown-gid` and `--chown-from-uid` flags. It exits non-zero unless every entry moved, so the game waits for the move and the kubelet retries a failed one. A running workload keeps the init containers it started with.
- **Group repair:** the file-only pod takes the server's resolved `fsGroup` (server override included) with `fsGroupChangePolicy: Always`, so each start gives the shared group read and write on every entry again, including files a game keeps private to its user (Minecraft 1.20.3+ saves `level.dat` and playerdata as mode 600). Kubernetes skips this on volume types without ownership management, such as `hostPath`.

### GameServer modpacks (spec 035)

Source: `operator/internal/controller/gameserver_modpack.go`. Contract: `specs/done_035-curseforge-modpacks/contracts/operator-modpack.md`.

- **Desired and observed state:** the API writes only `spec.modpack` (provider, project, pinned version, display labels, `backupFirst`, `requestId`); the pack never lives in `spec.env`. Every install POST sets a fresh `spec.modpack.requestId` (removals use the id in the remove annotation); a change parked in BackingUp or BackupFailed is superseded only when `spec.modpack` or that request id differs from `status.modpack.target`/`requestId`, never by an unrelated spec edit. The operator reports `status.modpack` (`phase`, `applied`, `backupName`, `message`, `target` and `requestId` of the in-flight change) and the `ModpackReady` condition (True when `phase=Applied`; False with reason `BackingUp`, `Applying` or `BackupFailed`; absent for servers that never had a managed pack).
- **Env rendering:** from the merged env (template, version, config, `spec.env`) the operator removes every env name any provider's `modpacks` block owns (`refEnv`, `versionEnv`, `apiKeyEnv`, each `env[].name`), so a stale `MODRINTH_MODPACK` in `spec.env` can never run a second pack. If `status.modpack.applied` is set it then appends that provider's fixed `env`, `refEnv=project` and, when `version` is set, `versionEnv=version`. While a change is not `Applied` the pod keeps rendering the previous `applied` pack.
- **State machine:** per `metadata.generation`: `Pending`, then `BackingUp` (only when `backupFirst` and the namespace has a restic backup destination; a `Backup` named `<server>-modpack-<generation>`, with no owner reference, so it survives deleting the server like scheduled backups, labelled `gameplane.local/modpack-change` and tied to the server by `spec.serverRef`; the GameServer reconciler watches such Backups and maps them to `spec.serverRef`), then `Applying` (render new env, StatefulSet rolls), then `Applied`. A failed backup sets `BackupFailed` with `message` and leaves `applied` unchanged; a new spec change starts again.
- **Concurrent edits.** Status and request cleanup use the resource version that the controller reviewed. A conflict triggers fresh evaluation. A same-name StatefulSet from a previous server cannot satisfy a quiet restart or rollout. A running server needs a fresh zero-player heartbeat for the quiet check.
- **Removal:** the API deletes `spec.modpack` and sets annotation `gameplane.local/modpack-remove` (JSON `requestId`, `backupFirst`). The operator adds the one-shot init container `modpack-wipe` that empties the active loader's mods mount, guarded by marker file `.gameplane-mods-wiped-<generation>`, then clears `applied`. A removal whose backup fails keeps `applied` and the annotation so the API can accept a retry with a new `requestId`. Only removal wipes the mods folder; installing or switching packs does not (OD-7 B).
- **Reinstall when the mods are gone:** a provider's `modpacks.installMarkers` (up to 4 paths relative to the data mount, each 1 to 128 characters, no absolute path, no `..`) names the files in which the image records a finished install without checking the mods (`.ftb-installed` for itzg FTBA). While a pack of that provider is applied and rendered (not for a removed pack, a server still on its pre-035 env, or a version without a per-loader mods volume), the pod carries the init container `modpack-markers`. On every start it deletes the listed files when the active loader's mods mount is empty; `lost+found` and the `.gameplane-mods-wiped-*` markers do not count as mods. It deletes nothing else on the data volume. The image then installs the pack again, which covers a removal followed by the same pack version and a server version change that mounts a new mods volume. Images that check their installed files themselves (mc-image-helper for Modrinth and CurseForge) leave `installMarkers` unset (spec 035 research R5a).
- **Legacy and adopted packs:** a server whose `spec.env` holds a `refEnv` value with no `spec.modpack`, or that carries `gameplane.local/modpack-adopted`, keeps the pre-035 env while its pod runs, so upgrading never rolls a pod whatever the order of operator and API sweep. For an adopted server with a known version the operator applies the pin with one restart once `status.agent.playersOnline` is 0, or at once when stopped or asleep (OD-8 B); never with players online. The annotation is removed when the pin is rendered.
- **Key sharing:** Built (`gameserver_modpack_key.go`). An admin opts in with annotation `gameplane.local/share-with-game-servers: "true"` on the managed Secret `gameplane-modreg-curseforge` in the control-plane credentials namespace; the Secret must also carry label `gameplane.local/mod-registry: "true"` and a non-empty `apiKey`. The operator reads that one Secret through the uncached APIReader using the get-only Role `<release>-operator-modreg-key`, scoped by `resourceNames`. For each server with an applied CurseForge pack it keeps a server-owned copy Secret `<gs>-curseforge-key` (key `apiKey`) in the server's namespace and sets the env named by the template's `capabilities.mods.registry.providers[].modpacks.apiKeyEnv` (for example `CF_API_KEY`) through an optional `secretKeyRef`. The key value never enters the pod template or the config hash. NotFound and Forbidden both mean not shared. Key sharing needs the chart's `<release>-operator-modreg-key` Role; a kustomize install (`operator/config/rbac`) has no such Role, so the read is Forbidden and the key is never shared. The operator re-reads the managed Secret every 60s (requeue). A rotation updates the copy within 60s without a restart. A share toggle or key deletion changes the env, which rolls the pod, so it applies only when the server has a known 0 players online, is stopped or asleep, or a pack change is already rolling it (OD-10 A); until then the copy and env stay as they were (a share-on copy is created early). `status.modpack.keyShared` reports the applied state. The env name is stripped from the merged env like the other pack env names.
- **Registry credential checks.** The source must be a live, ownerless Opaque Secret with a UID and resource version. A missing Secret type defaults to Opaque. Older installations may omit `gameplane.local/managed-by`. When present it must be `gameplane-api`. Keep DNS credentials, backup destinations, authentication credentials, external RCON grants, SFTP host keys and the agent CA separate. A conflicting marker prevents projection even when sharing is enabled. The API and operator share this policy in `gp-module/pkg/serveraccess/credentials.go`. See `gameserver_modpack_access_test.go`.
- **Tests:** `gameserver_modpack_envtest_test.go`, `gameserver_modpack_backup_envtest_test.go`, `gameserver_modpack_adopt_envtest_test.go`, `gameserver_modpack_remove_envtest_test.go`.

### GameServer DNS record sets (spec 046)

Source: `operator/internal/controller/gameserver_dns.go`. Contract: `specs/046-dns-record-managers/contracts/crds.md`.

- **Boundary:** the operator only writes the desired records into a `DNSRecordSet`; the DNS hub (`GameplanePanel/dns`) routes them to a zone, publishes them and writes the record set's status. Everything here runs only while the DNS add-on (`charts/gameplane-dns`, spec 058) is installed: `AddonReader` (`addons.go`) reads its mounted presence record at start and every 30 seconds, and every server is reconciled when it appears or goes. Without it the operator neither reads nor writes `DNSRecordSet`s: existing ones stay as they are, `status.dns` stays empty, and a `status.dns` or `DNSPublished` condition left from a time DNS was on is cleared. The ExternalDNS hostname hint on the Service is unchanged in both cases.
- **Which servers get one:** a server with an effective hostname (`spec.networking.hostname`, else the operator's per-template default hostname), with `spec.networking.dns.publish` not false, and with at least one record to publish. The record set has the server's name and namespace, `spec.owner` `{kind: GameServer, name}`, and a controller owner reference to the GameServer, so deleting the server deletes it.
- **Records:** one A or AAAA record at the hostname, from the first advertised template port that resolves to an IP, and one SRV record `_<service>._<protocol>.<hostname>` per `spec.srv` entry of the server's effective template revision, with target `<hostname>.` and the public port. TTL is 300 seconds.
- **Public address and port of a port**, first match wins: a `spec.networking.dns.publicMappings` entry for the port; a tunnel endpoint that is not private and has an IP; with `expose: Hostport`, the node's external IP and the container port; a LoadBalancer Service's ingress IP and Service port; a NodePort Service's node external IP and node port. ClusterIP alone, a private tunnel, a load balancer or tunnel known only by host name, and an unknown node address publish nothing. Addresses are written to the record set in their canonical spelling: an IPv4 address typed as `::ffff:192.0.2.1` becomes `192.0.2.1`, and an IPv6 address loses its leading zeros.
- **Skipped SRV entries:** an entry is left out, with its reason, when its service name is not a valid RFC 6335 name, it names no advertised port, its protocol is not the port's protocol (no protocol means TCP), the port has no known address or public port, the port's address is not the address the hostname resolves to, or the owner name is longer than 253 characters.
- **Ownership:** the operator updates or deletes a `DNSRecordSet` only when the current GameServer is its sole controller. A record set with the server's name that something else owns is left untouched; the server reports `status.dns.reason` "Not published: a DNS record set with this server's name belongs to something else" and `DNSPublished=False/NotPublished`.
- **Status:** `status.dns.reason` joins the reasons for skipped ports and SRV entries. `status.dns.records` mirrors the record set's per-record status for the records that are desired now. A `Published` or `Present` state is kept only when the record set's `status.observedGeneration` equals its generation and `appliedValues` are the desired values; otherwise the record shows `Pending`. The `DNSPublished` condition is True/`Published` when every desired record is `Published` or `Present`, False/`NotPublished` when one is `NotPublished`, else False/`Pending`.
- **Deletion:** when the hostname is cleared, `publish` is false, or no record can be built, the operator deletes the record set it controls, removes the `DNSPublished` condition, and keeps only the reason in `status.dns` (nothing when there is no reason). The hub's finalizer withdraws the records before the object goes.
- **Tests:** `gameserver_dns_test.go`, `gameserver_dns_address_test.go`, `gameserver_dns_envtest_test.go`, `dns_addon_envtest_test.go` (the add-on appears and goes).

### GameTemplateReconciler
- **Responsibility:** Lightweight; only maintains status.inUseCount (how many GameServers ref this template).
- **Watches:** GameServer creations, deletions and changes of `spec.templateRef.name`; other GameServer updates, such as agent heartbeats, start no reconcile. Each reconcile recounts the servers from the cache without copying them.
- **Deletion while in use:** the chart's ValidatingAdmissionPolicy `template-in-use.<release>.<namespace>` refuses to delete a GameTemplate whose `status.inUseCount` is above 0, for every caller except the operator's service account. The count can lag a moment behind the last server's deletion; the caller retries. The operator deletes a Module's template only after its own live check.

### BackupReconciler
- **Responsibility:** Drive Backup to completion: coordinate quiesce (if agent available), spawn restic Job, track snapshot ID.
- **Key functions:**
  - Restic preparation precedes quiesce: claim/fence the source, persist a preparation deadline, create the waiting worker, and require an uncached Running/Ready pod controlled by the exact Job UID. Before binding the first worker, a source StatefulSet requesting replicas must have an owned pod assigned to a node; initial creation/scheduling waits within the preparation budget, while a replacement after binding fails the copy. While the server's `<server>-data` volume is missing, being deleted or without storage, the progress message and the final deadline failure name it. An intentionally stopped raw source remains eligible without a pod. The worker mounts the PVC, initializes/probes the repository with a shared lock, then waits for an owned ConfigMap start token. Only after readiness does the operator persist the quiesce deadline, perform the pod-bound RPC and source postcheck, record the capture manifest, and grant the Backup UID/worker UID/source-fingerprint/expiry-bound token. Replacement pods cannot reuse it. Workers have no service-account token, use the shared backup resource settings and source tolerations, and prefer the observed game node; hard same-node affinity is opt-in.
  - Preparation defaults to 10m and a live freeze to 5m (`--backup-preparation-timeout`, `--backup-quiesce-timeout`, Helm `operator.backupPreparationTimeout` and `operator.backupQuiesceTimeout`). The operator pins the Job deadline before the checkpoint and records a separate freeze deadline with the pending pause. A confirmed or ambiguous pause retains the freeze limit. Raw copies, already-stopped sources, acknowledged flush-only checkpoints and explicitly unsupported first pause attempts use the remaining Job time. Restarts and replacement workers inherit the original limits. The waiting shell validates token expiry and bounds Restic with `timeout -s TERM -k 5`. On expiry or deletion the operator invalidates the copy, revokes authorization and cancels the Job. Save-on and owner release wait for live and terminating workers to drain. Pre-upgrade Jobs retain their original protocol and any previously recorded cutoff.
  - Initial source/fence waits share an existing preparation deadline. CSI captures and older Jobs without one persist a separate two-minute source-startup deadline after acquiring lifecycle ownership; queue age and restarts do not spend or reset that budget. Expired unavailable sources fail visibly and enter normal cleanup. A foreign same-name worker is awaited before acquiring ownership or quiescing. Existing owned workers continue through their original gate/completion checks without resolving the template again; template resolution failure when constructing a new worker aborts and releases only after drainage and save-on.
  - With quiesce and an agent client enabled, preparation is recorded once in `backup.gameplane.local/preparation`, bound to the target UID and StatefulSet UID/generation. `already-stopped` requires uncached proof of desired and observed zero replicas, caught-up observed generation, and no live game/PVC user pods or pending writer Jobs. Current copy workers are excluded by Job ownership. This path sends no agent calls and preserves suspend/idle/wake intent under the shared workload fence. It applies equally to restic and CSI copies.
  - Live preparation also pins the game Pod UID. The operator checks the agent's read-only `/v2/pods/{uid}/identity` endpoint before recording the first cleanup intent, then uses pod-bound quiesce/unquiesce routes; the agent rejects a different UID before RCON. A missing endpoint or identity mismatch fails closed without a legacy-route fallback. Ambiguous quiesce errors retain cleanup intent and the original Pod UID on both the Backup and shared owner. The v2 response must include the matching pause/resume outcome and boolean. A resume checks the pinned container before and after the RPC. The GameServer owner carries the original container ID and restart count through ownership transfer. Only a confirmed save-on or uncached evidence of original process exit (including replacement within the same Pod) permits cleanup; an HTTP timeout, unready pod, or terminating pod is insufficient. Legacy attempts without a UID retire only on absence/terminal proof and never adopt a new UID. `Unquiesced=True, Reason=SourceProcessGone` distinguishes process exit from an actual save-on RPC.
  - Live source proof also records the running `game` container's ContainerID and RestartCount, independently of the agent container. It is checked before and after quiesce and on each copy reconcile, including completion. A changed incarnation or missing/non-running game status after binding invalidates the capture even when the Pod UID and phase remain unchanged. Initial unavailable container evidence waits within the existing persisted startup/preparation deadline. In-progress legacy live preparations without this proof fail conservatively without backfilling an incarnation after quiesce; they remain parseable for cleanup, and completed historical manifests are unchanged. Observed workload/process replacement fails the Backup before it can report a restorable success. Owner recovery retains the pod UID even if the Backup is force-deleted, drains predecessor workers, and never sends its cleanup to a successor pod.
  - Imported legacy recovery records and backups without a recorded Pod UID cannot call unbound save-on, even if an agent is available. Their cleanup intent remains durable until an uncached read proves the game Pod absent or terminal and not terminating; a live or unready replacement is not exit proof.
  - Upgrade the operator and agent image together and allow existing GameServer pods to roll out the new agent and `GAMEPLANE_POD_UID` DownwardAPI env. Older agents fail the identity preflight before cleanup debt, so the workload can continue its upgrade after terminal cleanup releases the owner. Retry failed copies after rollout; preflight never bypasses protection. This does not automatically stop a running game.
  - Every copy, including `quiesce=false` and CSI snapshots, acquires the shared lifecycle owner before starting. The Backup pins its target in `backup.gameplane.local/target`; `backup.gameplane.local/owner` remains a compatibility marker. The shared owner is described below. Quiesce cleanup intent is recorded on both the Backup and the surviving GameServer before calling the agent, including partial failures. Cleanup waits for live copy workers; deletion cancels the copy Job with foreground propagation first. Every Backup carries the cleanup finalizer. Pre-upgrade quiesced workers are observed through completion even when overlapping legacy copies cannot acquire the new exclusive owner.
  - Orphan recovery preserves predecessor operation identities in the shared owner's `recovery` array, atomically with ownership transfer. Existing `backup.gameplane.local/recovering-owners` lineage is imported during migration. Deleting a recovering owner cannot hide an earlier worker. Normal CSI observation waits for ready/error, but cancellation durably invalidates incomplete captures before save-on. Force-deleted Backup recovery marks the exact owned snapshot aborted and requests UID-bound deletion; a missing Backup cannot expose that snapshot as a valid Gameplane capture.
  - CSI capture has a persisted deadline before quiesce, default 10m (`--backup-csi-capture-timeout`, Helm `operator.backupCSICaptureTimeout`), independent of Restic. API/creation errors, deadline expiry and deletion persist `backup.gameplane.local/snapshot-aborted` as a terminal decision, clear snapshot identity and fail the Backup before save-on. Late readiness cannot revive it. Snapshot/content identity is retained separately for reclamation. Cleanup verifies snapshot ownership and recorded UID, content reference UID/name/namespace and content UID, and deletes with UID preconditions. `Retain` or unverified resources remain for administrator action with names/UIDs in `SnapshotCleaned` conditions/events. Cleanup errors retry independently of save-on; deletion retains the Backup finalizer for pending reclamation but does not retain the game owner after confirmed save-on. The optional Helm `nativeRBAC.snapshotContentReclamation` grant authorizes content deletion for verified `Delete`-policy resources. Without it, a surviving content object requires administrator reclamation. See the [native Kubernetes permission matrix](../docs/native-rbac.md).
  - New PVCs referencing a Gameplane Backup-owned VolumeSnapshot require uncached successful-owner/snapshotID/UID/readiness checks and reject abort markers, including raw GameServer dataSource references. Existing PVCs do not depend on retained source metadata. External snapshots without a Gameplane Backup owner preserve the administrator direct-CRD contract; API authorization is separate.
  - **Worker storage.** Before launching a Restic, recovery-point, restore or wipe Job, check every mounted game claim against the live server controller. Check the source claim before a CSI capture too. A missing primary claim delays provisioning. An owned, unbound claim can still bind on first use with the game's placement constraints. Once every claim is bound, volume topology governs placement. If an existing claim has a different owner, resolve the ownership conflict before retrying. All-data operations recheck mounted claim UIDs, owners, binding and PVC protection before authorizing a copy.
  - Restic Job: mount data PVC, run restic backup to configured destination (S3, B2, rest-server, local fs). Job carries BackoffLimit and ActiveDeadlineSeconds from the reconciler's JobBackoffLimit / JobActiveDeadlineSeconds fields (operator flags --backup-job-backoff-limit / --backup-job-active-deadline-seconds, Helm operator.backupJobBackoffLimit / operator.backupJobActiveDeadlineSeconds; defaults 2 and 86400, applied when unset; spec 018 OD-027); only a Failed=True Job condition (set by jobPermanentlyFailed check) marks the Backup Failed. `status.message` then keeps the Job's failure reason and the exit code and reason of each failed container (`jobFailureSummary`, shared with Restore, at most five parts), because the Job and its logs expire ten minutes later; container output is never copied, since it can hold repository credentials. Pod SecurityContext takes FSGroup from the group the server last applied (`appliedBackupFSGroup`). A server that never started uses its resolved settings (override, else template), and a StatefulSet from before spec 030 uses the template's. With no group it is 65532. The Job's containers run as the server's applied user and group (`appliedBackupRunAs`: the record `status.security.applied` reads, or the resolved settings for a server that never started), so game files only their owner may read are covered and restored files belong to the game's user; with no applied user (image default) or root they run as 65532. The `restic-init` init container runs `restic init` when `restic cat config` cannot open a repository; `restic init` refuses one that already exists. An `s3:` repository runs `restic init` first, because restic retries reads from a missing bucket for minutes while init creates the bucket. Backup and recovery-point Jobs carry `gameplane.local/repository` (first 32 hex of the sha256 of the Secret's `repo`, trimmed of spaces and trailing slashes); `RepositoryGate` (shared by the Backup and Restore reconcilers) creates one only when no unfinished, unsuspended Job with that label in any namespace still lacks a successful `restic-init`. A Backup waits before claiming its server (reason `RepositoryBusy`, requeue 5s); if it loses the race at Job creation it waits holding its claim, with no copy deadline pinned. Unlabelled Jobs from before an upgrade are ignored. A finished Job gets `ttlSecondsAfterFinished: 600` once the Backup is Failed, or Succeeded with a snapshot ID.
  - Copy Job name: the copy Job is named after the Backup; a name over 63 characters (the job-name label limit) is truncated to at most 54 characters, with trailing `-` and `.` removed from the cut, plus `-<8 hex of sha256(full name)>` (`backupJobName`), and every lookup (worker Get, mirror/status, guard liveness, preparation drain, forget, log selector) uses that name. The forget Job's `gameplane.local/backup` label carries the same value, so it stays within the 63-character label limit. Deleting a Backup never waits on or deletes a Job at that name that another object controls (a Backup literally named like another one's shortened Job name).
  - **Snapshot tracking.** The Job must belong solely to the current Backup. The operator parses the Restic summary only from a successful Pod controlled by that Job, using the authorized worker UID when recorded. The server's last backup time advances only when every available source identity still matches. A replacement Job or authorization ConfigMap cannot inherit permission to copy or forget a snapshot. See `backup_logs_test.go`, `backup_lastbackuptime_test.go` and `backup_worker_ownership_test.go`.
  - Capture metadata: after ownership, workload fencing and quiesce admission, record `status.captureManifest` once before authorizing the prepared copy worker or starting CSI capture. It pins the GameServer UID, strategy, observed Pod/StatefulSet mount layout, PVC names/UIDs, included primary claim and excluded extra/mod/retained claims. `storage.extra[].backupRole` optionally declares `data` or `rebuildable`; absent declarations remain unclassified and excluded. Later template edits never rewrite the manifest. Legacy workers and old terminal Backups have unknown historical coverage, never reconstructed from the current template.
  - Achieved consistency: the `Consistency` condition is separate from copy phase and volume coverage. It stays Unknown until a usable snapshot identity is recorded; failed copies report `CaptureFailed`. Agent-confirmed quiesce, already-stopped/drained sources, unsupported/no-agent raw copy and unquiesced CSI snapshots have distinct reasons. Quiesce depends on the module commands and does not imply that excluded volumes were captured. The API exposes the stored status and the backup drawer shows consistency and included/excluded claims. `StoppedSource` records an observation, without adding a stop/copy/restart policy or multi-volume backup.
  - Snapshot cleanup on delete (`backup_forget.go`): restic-strategy Backups carry `BackupSnapshotFinalizer` (`gameplane.local/backup-snapshot-finalizer`, added on first reconcile, also for pre-existing non-Failed Backups; not added for volume-snapshot or Failed Backups). `finalizeDelete` runs the unquiesce stage (`BackupFinalizer`) first, then `finalizeSnapshot`: it deletes the Backup's own still-running Job (foreground, awaited), waits while a non-terminal Restore pins the Backup or its snapshot id, then runs Job `<backup>-forget` (`restic unlock || true; restic forget <id> --prune --retry-lock 10m`, backoff 3, deadline 1800s, 50m/128Mi requests and 512Mi memory limit, no PVC; the snapshot id is passed through env `FORGET_SNAPSHOT_ID` and must match `^[0-9a-f]{8,64}$`). Success sets `SnapshotForgotten=True` and a Normal `SnapshotForgotten` event; a Failed Job, a missing/incomplete repo Secret, a terminating namespace, or `maxSnapshotForgetWait` (45m, from annotation `backup.gameplane.local/forget-started-at`) sets `SnapshotForgotten=False` with a Warning `SnapshotForgetAbandoned` event and releases the Backup, leaving the snapshot in the repository. A Backup with no recorded snapshot id is released with `SnapshotForgetSkipped` when it may have written one. Backup Jobs run `restic backup /data --json --retry-lock 10m ...`. RBAC markers on `backup_controller.go` grant `backups` update/patch, `backups/status`, `backups/finalizers` and `jobs` create/update/patch/delete. Tests: `backup_forget_test.go`, `backup_forget_envtest_test.go`, `retention_terminating_test.go`; e2e `TestBackup_DeleteForgetsSnapshot` and the extended `TestBackupSchedule_RetentionTrimsPast`. Spec: `specs/done_020-backup-snapshot-forget/`.
  - Status: report phase (Pending/Running/Succeeded/Failed), error details.
- **Integrations:** Agent client (quiesce), Kubernetes Pod logs (restic output), VolumeSnapshot API (CSI backups).

### BackupScheduleReconciler
- **Responsibility:** Cron scheduler + retention enforcement.
- **Key functions:**
  - Parse spec.Schedule cron expression; report ScheduleValid condition.
  - Compute next firing time (a schedule that has never fired counts missed runs from its `metadata.creationTimestamp`, so a new schedule waits for its first real tick); create Backup CR when due. Scheduled Backups carry no ownerReference to the BackupSchedule; instead, they are tracked by the label `gameplane.local/backup-schedule: <schedule-name>` stamped at creation (same namespace). This allows Backups to persist when their BackupSchedule is deleted. Each scheduled Backup also records its provenance in the immutable `spec.origin` (`scheduleName`, `scheduleUID`, and the `serverUID` of the GameServer named by `serverRef` when the schedule fired; a CEL rule on the Backup root forbids adding, removing or changing it after creation, including by dropping the whole spec, and the API strips it from user-created Backups; the BackupReconciler fails a Backup whose `origin.serverUID` no longer matches the live GameServer, confirmed through the API reader, instead of capturing a replacement server). `backupFromSchedule` matches a Backup only when its origin carries this schedule's UID and the live GameServer's UID; `liveServerUID` returns no UID when the server is missing or when an inline schedule's controlling GameServer is not the live one (#960).
  - Concurrency: `Forbid` skips while any labelled Backup is in flight; `Replace` deletes only in-flight Backups that `backupFromSchedule` matches, so it never cancels a predecessor's Backup.
  - Last success: `status.lastSuccessfulTime` advances only from restorable Backups (`backupRestorable`: `Succeeded`, completion time, snapshot ID, and for `volume-snapshot` the bound VolumeSnapshotContent), never from a Backup still waiting for its Restic summary (#961).
  - Retention trimming: when at least one keep-last/keep-hourly/keep-daily/keep-weekly/keep-monthly/keep-yearly rule is positive, list Backups by label, keep only those `backupFromSchedule` matches and `backupRestorable` accepts, apply the rules, and delete excess. Backups without provable provenance (manual, pre-`spec.origin`, a recreated schedule's or server's predecessor) and Backups that are not yet restorable neither occupy a keep slot nor get pruned; with no live server nothing is trimmed (#960, #961). Omitted retention or all nonpositive keep rules disable trimming before any API lists or deletes. Backups already being deleted (non-zero `deletionTimestamp`, still held by their snapshot finalizer) are skipped when selecting candidates and computing the keep set. Deleting a restic Backup also forgets its snapshot (see BackupReconciler, "Snapshot cleanup on delete"), so a trimmed Backup stays `Terminating` until its forget Job finishes.
  - If any Backup falls outside the keep rules, the operator lists live Restores in the schedule's namespace once before deletion. An unfinished Restore protects its source Backup. A failed lookup prevents every deletion in that pass.
  - Ownership and destination checks (`schedule_identity.go`): the `<gs>-auto` schedule is rebuilt whole from `spec.backupPolicy`. A destination approved in the panel is pinned by Secret UID (`gameplane.local/access-destination-uid`); when it is gone or changed, the schedule does not fire and reports `ScheduleValid=False`/`DestinationUnavailable`. A pinned or owning server that is gone or replaced reports `TargetReplaced`.
  - Report RetentionTrimmed condition (success) or retention failure (TrimFailed).

### RestoreReconciler
- **Responsibility:** Drive Restore to completion: stop the target workload, run the restore, and release lifecycle ownership according to the restore's power-intent contract.
- **Key functions:**
  - Both restore strategies participate in shared lifecycle exclusion. A CSI restore reserves its new target with a Restore guard in the GameServer Create, then pins the target UID and adds the full owner. Its `initialStartup` mode permits the first workload to run, including PVCs using WaitForFirstConsumer; backup, wipe, restart, idle transitions and template rollout still wait for restore completion. The original server is unaffected.
  - Pin snapshot ID at observation (immutable during restore). For restic restores the same status write records `status.source` (`repoSecretName`, `backupUID`, `volumePolicy`, `captureFormat`, `captureManifest`), the part of the source Backup the Running phase reads. After that the Restore never reads the source Backup again: every pass, including `authorizeRecoveryRestore`, uses the view `restoreSourceFromStatus` rebuilds from status, so a deleted Backup (or one released by the 45-minute `maxSnapshotForgetWait` cap) no longer fails it with "source backup disappeared", and a Backup recreated under the same name cannot redirect it. CSI restores leave `status.source` empty and still fail (their VolumeSnapshot is garbage-collected with the Backup), as do restores pinned before the field existed. The 45-minute forget cap is unchanged.
  - Restic restores pin the target GameServer name/UID on the Restore and add a cleanup finalizer before acquiring an annotation guard on that GameServer. The guard records the owning Restore name/UID and is acquired with an optimistic resourceVersion update. Legacy restores also set spec.suspend=true; v2 restores with a pinned recovery plan preserve the target's current spec.suspend and stop through lifecycle ownership. Other restores targeting that server wait; restores of independent targets may run concurrently. The game workload remains suspended while the guard exists, even if a power request clears spec.suspend; data-wipe reconciliation also waits for the guard to clear.
  - A nonempty pending data-wipe request blocks guard acquisition, including after wipe failure. Restore status explains this wait. An uncached read of the fixed-name wipe Job identifies a failed current request only when the current GameServer controls it, its token matches, and it reports Failed=True; DataWipe=False alone is insufficient. Confirmed failure reports that restore is blocked and asks the operator to inspect wipe Job logs and resolve the wipe failure. The restore does not cancel or acknowledge the wipe, since an in-flight wipe reconciliation could still create a writer. The wait message clears when restore acquires the target normally.
  - Suspend: wait for Suspended/Stopped status plus the actual workload: the owned StatefulSet must exist, request zero replicas, report zero replicas, and have observed its current generation. An absent StatefulSet waits for workload reconciliation. Every pinned template snapshot must resolve. A legacy primary-only worker with no pin can use the recorded server placement after its catalog entry is removed. The worker pool and toleration restrictions still apply. No live or terminating game pod or pod mounting the data PVC may remain. Nonterminal Jobs mounting that PVC must also finish before a new restore Job starts. These checks use the uncached API reader and run again immediately before creating the Job.
  - The stopped StatefulSet also receives the owning Restore guard. A successful fence write immediately requeues the Restore to repeat the workload and writer checks; only external drainage waits use the polling delay. Its mutation callback honors that guard even when the GameServer cache snapshot predates acquisition, fencing delayed scale-up writes with the StatefulSet resourceVersion. Cleanup removes both guards after workers drain.
  - **Recovery point** (`restore_recovery_source.go` and `restore_recovery_point.go`, spec 049). The default `--backup-pre-restore-recovery-point=true` corresponds to `backups.preRestoreRecoveryPoint.enabled`. A panel Restic restore binds `gameplane.local/access-recovery-point-name` and `gameplane.local/access-recovery-point-uid` to a usable repository on the **target**. Its policy takes priority. If the target has no policy, select the first eligible labelled destination by name from a complete namespace list. Missing, changed or unapproved destinations prevent the overwrite. Only a direct Kubernetes Restore with no panel pins retains the source repository default.
  - In Suspending, after the target has stopped, the Restore-owned `recovery-point-<restore>` Job runs `restic backup` with the Backup pod's read-only mounts, applied security settings and worker placement. An all-data v2 plan contributes every pinned root. The tags are `gameplane`, `gameplane-pre-restore` and `restore-uid-<uid>`, with host `gameplane-<server UID>`. The Job records the snapshot ID in its termination message. Create the suspended cleanup Job before recording `status.preRestoreSnapshot` (`snapshotID`, `repoSecretName`, `takenAt`) and `RecoveryPoint=True` (`Taken`). Only then may the Restore move to Running and write. Failure, an unreadable ID or placement rejection stops the operation before overwrite. Later failures identify the recovery snapshot and repository. Skip this step for CSI, an already Running Restore or when recovery points are disabled.
  - Restore Job: mount snapshot (from VolumeSnapshot or restic), run restic restore. Job carries BackoffLimit and ActiveDeadlineSeconds from the reconciler's JobBackoffLimit / JobActiveDeadlineSeconds fields (operator flags --backup-job-backoff-limit / --backup-job-active-deadline-seconds, Helm operator.backupJobBackoffLimit / operator.backupJobActiveDeadlineSeconds; defaults 2 and 86400, applied when unset; spec 018 OD-027); Job failure is recognized only from a Failed=True condition. Legacy in-flight Jobs without the pinned target annotation fail the Restore and are canceled/drained; operators can start a fresh Restore after cleanup. Pod SecurityContext takes FSGroup from the group the server last applied (`appliedBackupFSGroup`). A server that never started uses its resolved settings (override, else template), and a StatefulSet from before spec 030 uses the template's. With no group it is 65532. The Job's containers run as the server's applied user and group (`appliedBackupRunAs`: the record `status.security.applied` reads, or the resolved settings for a server that never started), so game files only their owner may read are covered and restored files belong to the game's user; with no applied user (image default) or root they run as 65532. Once the Restore is Succeeded or Failed, its finished restore and recovery-point Jobs get `ttlSecondsAfterFinished: 600`; the recovery-point Job also gets it once `status.preRestoreSnapshot` is recorded.
  - Resume: once the restore Job succeeds and its live pods have drained, persist Succeeded before releasing the matching guard in the same pass. Legacy restores clear spec.suspend; v2 restores preserve current suspend, idle and restart intent, so a suspended target stays suspended. This ordering survives interrupted status writes or operator restarts; it does not wait for the GameServer to reach Running again. Failure/deletion cancels active owned Jobs with foreground deletion, retires CSI initial-startup permission and suspends the target while retaining the guard/finalizer. Release additionally requires an owned StatefulSet with desired/observed zero replicas at its current generation, no live or terminating game/PVC writer pods and no pending PVC writer Jobs. Orphan recovery applies the same stopped-target proof before admitting a successor, preserving the template while forcing zero replicas. Successful CSI restores keep their initial workload running. Target recreation fails the old restore; cleanup never changes the replacement server.
  - Status: report phase (Pending/Suspending/Running/Succeeded/Failed). `RestorePhaseResuming` is declared on the type but never assigned by this reconciler (F-260).
  - **CSI reference copies.** A volume-snapshot restore that provisions a new GameServer plans copies of source-owned Secret and ConfigMap references in `spec.env` and the tunnel credential. It verifies source ownership before creation and before each copy. The operator creates the server with rewritten names and maintains the copies while the restore runs. An existing copy needs the restored server as its sole controller. The restore fails on ownership conflicts. Transient reads and writes requeue within the 10-minute limit that starts when the operator first plans the new server. That limit covers copies and waiting for the server to run.
  - **Panel-reviewed CSI restores.** Each `restore.gameplane.local/copy-plan` entry includes the original UID (`origUid`). With copies, `restore.gameplane.local/input-plan` binds the plan to the template name, version, image, ordered environment references and tunnel recipient. The digest excludes literal environment values and Secret data. Reject ambiguous sources, reused credential roles, reserved service credentials, shared copies and changed plans. A verified completed copy can survive deletion of its original. Direct restores predating the panel pins retain their original recovery path. The new server belongs to the panel requester and starts with capture and node diagnostics off.

### Restore from an uploaded archive (spec 041)
- **Responsibility:** Drive an upload Restore (`spec.upload` set) through receive, check, confirmation and copy. The target server keeps running until the user confirms; the suspend, fence and resume path is the restic restore's own.
- **Pending:** requires the archive worker image and agent CA Secret (else Failed). Loads the target server and its volumes (missing server Failed). Chooses the staging class: the `--backup-upload-staging-storage-class` flag, else the alphabetically first default StorageClass; none fails with `NoStagingStorageClass: ...`, before anything is created or the server stops. Creates the staging PVC `<restore>-staging`, sized to the declared upload size plus twice the target volumes' capacity (unpacked content and the spec 048 safety copy) rounded up to whole Gi (1 Gi floor), with node affinity from the target volumes. Creates `<restore>-receive` (Secret, Service and receiver Pod, `agent archive-worker receive`). The Restore enters `Receiving` with the staging claim name in `status.upload`.
- **Worker ownership.** The receiver, TLS Secret, Service, staging claim and copy Pod must belong exclusively to this Restore. The operator checks the staging claim again before starting the copy. A namesake cannot report a result. Cleanup reads each child and limits deletion to the observed UID and resource version. See `archive_worker_ownership_test.go`.
- **Receiving.** The operator publishes `status.upload.receiverService` once the owned receiver Pod is running and Ready and the owned ClusterIP Service selects this Restore UID and worker mode. It clears the route on readiness loss. The API waits for that field before streaming, so provisioning the staging volume does not consume the gateway request deadline. See `TestRestoreUpload_ReceiverPublicationFollowsReadiness`. The operator reads the terminal summary and performs the following checks before changing the server (FR-013).
  - `plain` archive: `spec.upload.confirmedTemplate` must equal the server's template name.
  - `gameplane` archive: the manifest's template name must equal the server's; every volume the server uses must be present in the archive, except that an archive of a capture format 1 backup (its only volume is the single `data` folder) is matched like a plain archive when the server has no volume named `data`; a `gameVersion` older than the server's adds a warning (only the leading release numbers are compared, when the rest is empty, a catalog loader suffix like `-paper` or a custom `+<loader>`; equal numbers, pre-releases and snapshots never warn).
  - A `.zip` adds a warning that file permissions were reset.
  - A missing manifest, or a manifest with a newer `formatVersion` than the worker reads, fails.
  - Pass: `status.upload` records kind, manifest summary, unpacked bytes, warnings and `receivedAt`; phase `AwaitingConfirmation`; receiver Secret, Service and Pod are deleted. Fail: phase Failed, then all upload objects are removed (staging PVC and copy Pod).
- **AwaitingConfirmation:** waits for `spec.upload.confirmed`. The window is 30 minutes from `receivedAt` (`uploadConfirmTimeout`); expiry fails with `confirmation timed out`. On confirmation the target and archive are re-checked (a failure is refused before suspend), the target is claimed under the restore guard, then the restore moves to Suspending through the same suspend and fence path as restic restores.
- **Recovery point for an upload** (spec 049). Before the copy Pod starts, capture all target volumes under `/volumes/<logical>`. Verify any pinned target policy and fail on loss of its approval. For an unpinned target, use a usable `spec.backupPolicy.repoRef` or the first usable `gameplane.local/backup-destination=true` Secret by name in the namespace. Both need `repo` and `password`. If neither is usable, record `RecoveryPoint=False` (`NoBackupDestination`) and proceed without a point. Failure of the recovery Job prevents the copy, removes upload objects and leaves the server suspended.
- **Copy:** a copy Pod (`<restore>-copy`, `agent archive-worker copy`) mounts the staging claim and each target claim at `/targets/<logical>`, and replaces each volume's contents from the staged `volumes/<name>` tree. A plain archive, and a capture format 1 Gameplane archive, copies only onto the primary data claim, as `data`. When all files of a plain archive sit in one top folder, the receiver reports it and `status.upload.topFolder` shows it; the user sets `spec.upload.dropTopFolder` together with `confirmed` (it cannot change afterwards). With `dropTopFolder: true` the copy Pod gets `ARCHIVE_COPY_DROP_TOP_FOLDER` and copies the folder's contents; false or unset keeps the folder. The copy Pod mounts the staging claim read-write with `ARCHIVE_COPY_SAFETY=true` (spec 048) and `status.upload.safetyCopy.phase` becomes `Taking` before it is created, so an operator that stops in between finds no Pod and runs a rollback Pod. A running copy Pod without `ARCHIVE_COPY_SAFETY=true` (started by an operator before 048) is marked with the annotation `restore.gameplane.local/copy-without-safety=true` instead; if it fails without a report or disappears, the Restore fails with `may be partly replaced` as before 048. Success deletes the copy Pod and the staging PVC (phase `Removed`), then resumes the target by the restic path and sets Succeeded. Copy Pod failure is read from its report (`safetyCopy`): `removed` sets Failed with `copy failed before any volume of <server> changed: <reason>; the server is started again`; `rolled-back` sets Failed with `copy failed: <reason>; the server's data was put back as it was; the server stays stopped` (phase `RolledBack`, event `RolledBack`); a report without the key (an older worker) keeps `copy failed partway: data on <server> may be partly replaced; the server stays stopped`. A copy Pod that ended Failed without a report or with `rollback-failed`, or that disappeared after it started, leads to phase `RollingBack`: rollback Pods `<restore>-rollback-<n>` (`agent archive-worker rollback`, same mounts, user and node as the copy Pod) run from the journal, at most 3, 2 minutes apart, counted in `rollbackAttempts`. A Pod in phase `Unknown` is waited for, never rolled back under. A rollback Pod that disappeared, or that stayed Pending for 30 minutes and is removed, counts as failed at the time recorded in the annotation `restore.gameplane.local/rollback-failed-at` (`<attempt>@<time>`); the next one starts 2 minutes after that, once the removed Pod is gone. A succeeded rollback Pod sets Failed with the put-back message, or, when it found no journal (`removed`), with `copy failed before any volume of <server> changed`. A Restore that failed this way (phase `Removed`, no volume past `Saved`) is the one failure after which cleanup starts the server again (spec 048 FR-002). After the third failure the staging claim is kept: the Restore's owner reference is removed, label `restore.gameplane.local/safety-copy-kept=true` and annotations `restore.gameplane.local/restore-name`, `restore-uid` and `safety-copy-keep-until` (now + `--backup-pre-restore-recovery-point-keep-days`, absent for 0) are set, `keptClaimName`/`keepUntil` are recorded, phase `Kept`, event `SafetyCopyKept`, and the Restore fails saying the volumes may be partly replaced and where the old data is. Deleting a Restore whose safety copy is `Taking` or `RollingBack` keeps the Restore, through its finalizer, and its worker Pods until the copy or roll-back ends as above; only then do the upload objects go. If the copy can no longer be followed (the target server is gone), the claim is kept the same way. When the staging claim is already gone at that point, phase is `Lost` (event `SafetyCopyLost`) and the Restore fails saying the data may be partly replaced. `SafetyCopyCleanupReconciler` deletes a kept claim once its keep-until time passed, only when it has no owner and is named `<restore-name>-staging`. Cleanup never resumes the server, except after a copy that failed before any volume changed (above). The receiver and copy Pods run as the server's applied user (`appliedBackupRunAs`, else 65532), because staged files can be owner-only and the copy takes target modes from them. The receiver's user is recorded on the staging claim (`restore.gameplane.local/receiver-user`); a different user at confirmation or copy fails the Restore before any data changes. A claim without the record was received as 65532 and is copied as 65532.
- **Cleanup:** every terminal phase removes the receiver objects, copy and rollback Pods and the staging PVC, except a kept staging claim (spec 048), which no longer has the Restore as owner. A client disconnect before confirmation makes the API delete the Restore (cleanup runs on a context detached from the request); the server is never touched. A missing staging class fails the Restore in Pending before any server stop; the API reports it as `server.restore.upload.no_storage_class`.
- **Tests:** `restore_upload_test.go` (checks, class selection, sizing, timeouts), `restore_upload_legacy_test.go` (capture format 1 archives), `restore_upload_envtest_test.go` (no storage class, wrong game refused before suspend, plain archive needs template, confirmation timeout, client disconnect cleanup, copy failure leaves server stopped, staging PVC deleted on all paths).

### RecoveryPointCleanupReconciler (spec 049)
- **Responsibility:** Remove pre-restore recovery points after `--backup-pre-restore-recovery-point-keep-days` (Helm `backups.preRestoreRecoveryPoint.keepDays`, default 7, 0 to 3650; 0 keeps them), also when their Restore was deleted after the recovery point succeeded (see Known gaps).
- **Record:** when a recovery point succeeds the RestoreReconciler creates the suspended Job `recovery-point-forget-<restore UID>`: label `restore.gameplane.local/recovery-point-cleanup=true`, annotations `restore.gameplane.local/recovery-point-taken-at` (RFC 3339), `restore.gameplane.local/restore-name`, `restore.gameplane.local/restore-uid`; Pod = `buildForgetPodSpec` (`restic forget <id> --prune`, already-gone counts as success), Pod label `app.kubernetes.io/name=gameplane-backup-restore` for the backup egress policy; backoff 3, deadline 1800 s (counted from resume). No owner reference: the record outlives the Restore. A suspended Job creates no Pod, and anyone able to create one can already create Jobs that mount the repository Secret.
- **Repository identity.** The suspended Job and its retries preserve the approved repository name and Secret UID. Recheck the label, original UID and credentials before unsuspending. A missing or replaced destination leaves the cleanup suspended with a `DestinationUnavailable` warning.
- **Reconcile** (Jobs with that label only): a succeeded Job is deleted (background propagation); a started Job is left to the Job controller; a suspended Job is unsuspended once `taken-at + keepDays` and its `retry-after` (if any) have passed and its Restore (same name and UID) no longer exists or is Succeeded/Failed, else requeued at the later of the two times (or after 10 minutes while the Restore runs). keepDays 0, or a missing or unreadable `taken-at`, keeps it suspended for good. Deleting the suspended Job keeps the recovery point. Runs also when `--backup-pre-restore-recovery-point` is false.
- **Retry:** a failed Job (condition `Failed=True`; `forget --prune` waits at most 10 minutes for the repository lock) is replaced by a suspended copy `recovery-point-forget-<restore UID>-<attempt>` (attempts 2 to 8) of its Pod template, without the Job API's selector labels, annotated `restore.gameplane.local/recovery-point-cleanup-attempt` and `restore.gameplane.local/recovery-point-cleanup-retry-after` (1 h after the first failure, doubling to at most 24 h). The copy is created before the failed Job is deleted, so a crash leaves two records, never none. Each retry emits a Warning event `RecoveryPointCleanupFailed` on the new Job; after the 8th failure the failed Job stays with a Warning event `RecoveryPointCleanupGaveUp`, and the snapshot stays in the repository.
- **Name collisions:** the RestoreReconciler accepts an existing `recovery-point-forget-<restore UID>` (and the reconciler an existing retry name) only when it carries the cleanup label and the same `restore-uid` annotation; otherwise it returns an error and the Restore stays in Suspending without writing.
- **Known gaps:** (a) a Restore deleted while its recovery-point Job still runs: the Job is garbage-collected and a snapshot restic may already have written gets no cleanup Job (`restic snapshots --tag restore-uid-<uid>` finds it); (b) a repository Secret deleted before day N makes each attempt fail on its deadline (1800 s) until the retries run out; (c) after the last retry the snapshot stays until removed by hand.
- **RBAC:** none new: Jobs are read cluster-wide and written in managed namespaces, as for every other operator Job; events are already granted cluster-wide.
- **Tests:** `restore_recovery_point_test.go`, `restore_recovery_point_cleanup_test.go`, `restore_source_pin_test.go`, `restore_recovery_point_envtest_test.go`.

### BackupExportReconciler (spec 041)
- **Responsibility:** Run one download worker per BackupExport and report its state. The API creates the BackupExport, streams from the worker, and deletes the BackupExport when the transfer ends. The operator never streams bytes.
- **Validation (every pass, before any Pod):** the Backup must exist (else Failed `backup not found`); its UID must match `spec.backupUID` (`backup was replaced`); its phase must be Succeeded (`backup has not finished`); its strategy must not be `volume-snapshot` (`snapshot backups cannot be downloaded`); it must have a snapshot ID and repo reference (`backup has no restic snapshot`); and its repository Secret must exist with the required keys. Re-checking on every pass means a Backup deleted or replaced mid-download ends the export with an error rather than a file.
- **Worker:** one Pod named after the BackupExport (built by the shared `buildArchiveWorkerPod`, archive mode `export`), a ClusterIP Service of the same name (`status.serviceName`), and a TLS Secret whose certificate outlives the TTL by one hour. The Pod runs as UID/GID 65532 with RuntimeDefault seccomp, runs `/tools/restic` from the restic image, takes `RESTIC_REPOSITORY` and `RESTIC_PASSWORD` from the Backup's repository Secret, and receives `ARCHIVE_SNAPSHOT_ID`, `ARCHIVE_FORMAT` and `ARCHIVE_MANIFEST` (the manifest is built by the operator from the Backup; when the capture manifest names no template but records the server UID, the template name comes from the Backup's GameServer if it is still that server; revision and game version stay empty). It carries `app.kubernetes.io/name=gameplane-backup-restore`, so the chart's backup egress policy lets it reach the repository. Its `activeDeadlineSeconds` equals the TTL. Worker objects are controller-owned by the BackupExport and are garbage collected with it.
- **Worker ownership.** The Pod, Service and TLS Secret must belong exclusively to this BackupExport. A conflicting resource blocks preparation. Cleanup preserves unrelated resources and checks both UID and resource version before deletion.
- **TTL:** `spec.ttlSeconds` (60 to 86400), else `--backup-export-ttl` (Helm `backups.exportTTL`, default 1h). At creation plus TTL the export becomes Expired (`download expired`) and its worker is deleted.
- **Phases:** Pending until the worker is Ready (Ready), then Completed when the worker exits 0 with its report (`bytesSent`), or Failed with the worker's termination reason (default `export worker failed`). Terminal exports have their worker deleted; the BackupExport itself is deleted by the API.
- **Tests:** `backupexport_controller_test.go`, `backupexport_template_test.go`, `backupexport_envtest_test.go`.

### Shared lifecycle exclusion

`lifecycle_operation.go` is the admission boundary for Backup, Restore and data
wipe. `operations.gameplane.local/owner` on each GameServer stores kind, name,
operation UID, target UID and admitted generation. Wipes use the GameServer UID
plus their existing request token. Acquisition refreshes the target with the
uncached reader and commits the owner and compatibility guard in one checked
resourceVersion Update. Existing owners never expire on time alone. Independent
servers remain concurrent; compatible reader modes are not supported.

After acquisition, backups fence the owned StatefulSet with a checked metadata
write and wait for its current generation and rollout revision to be observed.
Workload mutation reads ownership inside its callback: backup ownership freezes
replicas and the complete PodTemplate, while restore/wipe may stop the existing
workload but cannot roll it. A missing workload is created stopped so it can be
fenced. Idle sleep/wake and restart acknowledgment use checked writes; a stop RPC
is preceded by a checked durable stop intent which prevents backup admission
until that process drains. Ordinary Services, credentials and status continue
reconciling while operations hold the workload.

A successor can recover a missing owner under exclusive ownership. The
GameServer reconciler also recovers a deleted `preserve` Backup on its own,
checking the owner's UID even if another Backup has the same name. It revokes
and drains the original workers before retrying any pending save-on against
the recorded game process. Until resume or process exit is verified, it retains
the workload fence and reports `RecoveryIntervention` on the GameServer.
Recovery preserves current power intent. The GameServer retains predecessor
identities across repeated force deletion. Owned Jobs
are canceled with UID preconditions and foreground propagation; independently
inventoried live or terminating worker pods and pending CSI captures retain the
guard. Saving is restored only after recovery workers drain. The workload remains
frozen during recovery even when the successor is a Restore or wipe, except
that an orphaned Restore's initial workload must scale to zero with its template
preserved. An existing wipe guard does not skip this workload reconciliation.
Wipe cancellation, replacement, success cleanup and worker creation wait until
all predecessor workers and quiesce cleanup finish. Immediately before worker
creation, an uncached read must still show the same durable wipe owner with no
pending recovery; the compatibility guard alone cannot authorize a launch. Terminal
state and existing cleanup intent are preserved before releasing the owner;
failed/canceled restores remain suspended. Generation changes to active Backup
or Restore specs fail the operation and enter cleanup rather than authorizing a
different copy under the old owner. See [operator operation recovery](../docs/operator-operations.md).

If placement rejects a wipe that would first bind the data volume, the operator
checks that the current request owns the wipe and that no wipe Job or live
worker remains. It records
`DataWipe=False` with reason `PlacementRejected`, consumes the rejected request,
and releases its guard. A canceled request can also finish cleanup while the
server's placement is invalid. A suspended server with an already-bound data
volume can complete its wipe on the existing volume topology once the game
and other writers have stopped. A failed wipe Job retains its guard and logs
until cancellation or replacement because it may have partially cleared data.

### Stopped multi-volume recovery

Backup/BackupSchedule powerPolicy defaults to preserve; stop-copy-restart uses
durable lifecycle ownership and graceful stopping without spec.suspend mutation.
volumePolicy defaults to primary-only; all-data Restic includes classified data
extras and active separate mod claims, excluding rebuildable prerequisites.
CSI rejects the opt-in policies. All-data manifests and restore plans pin logical
roots, paths, claim UIDs and template/version provenance. Prepared restore workers
receive Pod-bound authorization only after mounted claims and mapping revalidate.
V2 restores stop through lifecycle guards and preserve current power intent on
success. Failed/cancelled writes stay suspended. Orphan stopped backups recover
autonomously through the GameServer owner; unknown provenance remains fenced.
RecoveryIntervention is removed only after cleanup has durably released lifecycle
ownership and its compatibility guards; unresolved owners retain the condition.
See [the recovery contract](../specs/done_033-stopped-multivolume-recovery/contracts/recovery.md)
and [operator operations](../docs/operator-operations.md) for defaults and failures.

#### Recovery runtime identity

An all-data backup records the game container's image reference and observed CRI image ID in `status.captureManifest.runtime`. The observation comes from the owned StatefulSet's ordinal using the primary PVC. A stopped server can reuse its last observation while the StatefulSet UID, primary PVC UID and data revision still match. Before an in-place restore or wipe can write, the operator stamps the stopped, fenced StatefulSet's Pod template with the operation's data revision. A subsequent capture needs an observation from a Pod carrying that revision.

A stopped backup binds the admitted game process to its Pod UID, container ID and restart count. An observed replacement during shutdown fails the capture. If the Pod disappears between observations, the capture retains a matching immutable image pin and drops the unconfirmed CRI image ID. The prepared backup worker reads the installed build from the primary volume read-only.

A native restore compares the target's selected image and available runtime evidence with the capture, then checks the installed build before releasing the copy token. `status.recoveryPlan.runtimeCompatibility` is `Verified` when both the image and build match. A known mismatch fails before writing. Incomplete or incomparable evidence allows recovery with `Unknown` compatibility, including on a blank clone. A restore from a legacy primary-only backup reports `RuntimeCompatible=Unknown`.

An archive export includes `runtime` in `gameplane-backup.json` when its source capture provides runtime evidence. Upload restore checks the target image during admission. Its copy worker compares the installed build before clearing any volume. [Agent inspection contract](../agent/specs.md#installed-game-build)

#### Restic parent selection and accounting

New workers use the bound GameServer UID as their Restic host. The first backup after upgrading may have no matching parent. Historical snapshots remain restorable by ID. `status.size` records the logical bytes processed. `status.bytesAdded` records the packed bytes added by that run, including a measured zero. Retention and pruning operate on shared repository data independently.

### Failed StatefulSet rollout recovery

A StatefulSet with ordered pod management does not replace an old-revision pod until that pod is ready, so a corrected setting would never reach a server that crashes or hangs during startup. When the StatefulSet has a newer revision and the pod on the old one is not ready, the GameServer controller requests a pod eviction with UID and resource-version preconditions. This includes a pod that is still starting or runs between two crashes. It leaves a ready pod to the normal rolling update. It also leaves a pod whose game container is ready, or was ready since it last started, unless the pod has failed or a modpack change is `Applying`. It checks live workload ownership, desired replicas, revision and lifecycle fences. The StatefulSet recreates the pod. Disruption budgets can delay recovery.

Recovery first claims the GameServer's shared lifecycle owner for the exact
failed pod UID and GameServer generation. Backups, restores, wipes and template
rollouts wait through eviction and termination of that UID. On restart the
controller resumes the claim before validating new render inputs. A disruption
budget refusal releases the claim so other operations can proceed during the retry delay.
While an accepted eviction drains, ordinary resources and status keep reconciling;
the shared owner preserves the workload's replica count and complete Pod template
and defers new power operations until the old UID disappears.

### ModuleSourceReconciler
- **Responsibility:** Index module sources and surface available modules into status.
- **Key functions:**
  - Refresh on interval (spec.refreshInterval, default 1 hour, minimum 1 minute).
  - Fetch module metadata (module.yaml) from source (OCI, git, HTTP, local dir, upload).
  - A git source with no `spec.git.ref` (or an empty one) indexes `master` (CRD default and `newGit` fallback).
  - Report status.modules[] with name, version, digest, description.
  - Resolve `spec.oci.pullSecretRef` (dockerconfigjson), `spec.git.secretRef` or `spec.http.secretRef` in the module credential namespace. A Git or HTTP Secret must carry `gameplane.local/git-source-url` or `gameplane.local/http-source-url` respectively, matching the exact source URL. HTTP archive redirects proceed without credentials. Authenticated Git requires the final repository URL.
  - Fetchers and signature verification reject `kubernetes.io/service-account-token` Secrets before using any of their data.
  - Report IndexFailed condition if fetch fails.

### ModuleReconciler
- **Responsibility:** Materialize Module → GameTemplate.
- **Key functions:**
  - Resolve module name/version via ModuleSource status.modules catalog.
  - Fetch OCI bundle (oras pull). The manifest body must hash to the manifest digest, and each layer body to the digest the manifest lists for it; a mismatch fails the pull (`PullFailed`). Layer sizes are capped before anything is read: `module.yaml` 256 KiB, `template.yaml` 4 MiB, `README.md` 1 MiB, `icon.png` 1 MiB (the manifest-declared size is checked and the read is also length-limited); a larger layer fails the pull, layers with any other title (outside `locales/*.json`) are never read, and the declared sizes of all read layers together may not exceed the per-layer caps plus the 4 MiB locale budget. Locale layers keep their own 900 KiB/4 MiB limits. The signature check therefore covers every byte the bundle contributes.
  - Verify cosign signature if ModuleSource.spec.verify declared. On a successful install, record which digest was actually checked and under which policy in `status.verifiedDigest`/`status.verifyPolicy` — but only when the source declares a policy (key or keyless); a source with no `spec.verify` uses the always-succeeding Nop verifier, so nothing is recorded, even though `Verify()` returns nil. Both fields are cleared (left empty) on that no-policy path so a policy added to the source later doesn't make an already-installed Module look verified. The API and web dashboard use `verifiedDigest` (not the source's current policy) to decide whether the solid "verified" badge is warranted, as opposed to the softer "policy" badge for a declared-but-unchecked source.
  - Enforce `spec.digest`: a resolved bundle with a different digest fails with `DigestMismatch`. A Ready Module counts as converged only while a set `spec.digest` equals `status.appliedDigest`, so a pin added or changed after install is checked on the next reconcile.
  - The catalog's ModuleEntry.Digest describes only its LatestVersion's content, never an older pinned one, so convergence only compares `status.appliedDigest` against it when `spec.version` (or its resolved default) equals `LatestVersion`; a version pinned below latest converges without comparing the latest digest once its current generation is applied. Changing the Module's source, logical name, or other spec fields forces a fresh pull/apply even when the desired version string is unchanged.
  - Extract module.yaml + template.yaml from bundle.
  - Create GameTemplate CR with owner reference to Module (delete Module → delete template). A converged Module still confirms the owned GameTemplate exists on every reconcile — bypassing the CRD to delete it directly (e.g. `kubectl delete gametemplate`) is not supported (see the house rule above) and the next reconcile recreates it from the already-applied bundle.
  - Publish translations only to the `<template>-locales` ConfigMap controlled solely by this GameTemplate. Preserve unrelated ConfigMaps when translations disappear. Status and problem fingerprints use optimistic locking so an older reconcile cannot replace a newer result. See `module_locales_test.go`.
  - When the bundle's publisher is verified, record the origin in an immutable ConfigMap controlled by the Module (module ConfigMap namespace) and name it in an annotation on the GameTemplate (`module_access_proof.go`). Template-declared permissions and quick actions rely on this record.
  - Validate operator version against bundle's gameplaneMinVersion.
  - Report the root cause (signature mismatch, version too old, fetch failed, etc.) via the `Ready` condition set to `False` with a reason string naming the specific failure — there is no separate `InstallFailed` condition type.
  - Retry a Failed Module every `minRefreshInterval` (1 minute) via `RequeueAfter`. A spec change (new generation) or a change to its ModuleSource reconciles it at once. A same-generation retry keeps Phase=Failed while it re-pulls (no Pulling flip), and status is written only when something other than condition timestamps changes, so a Module stuck on the same failure does not rewrite its status or re-queue itself (F-258).
  - **Finalization:** Module deletion clears the ModuleFinalizer and deletes the owned GameTemplate. When the Module object deletion completes, the finalizer removal ignores NotFound errors (the Module may be deleted before the Update reaches the API server).

### ClusterStatusReconciler
- **Responsibility:** Periodic health checks on remote clusters.
- **Key functions:**
  - Guard: reserve "local" cluster name (returns Unhealthy + "NameReserved").
  - Read kubeconfig from Secret (spec.kubeconfigSecret). A kubeconfig that `operator/kubeconfig` refuses (embedded exec/file credentials, a cluster `proxy-url`, a server that is not an `https://` URL without credentials, query or fragment, or a metadata/link-local server) sets phase Unhealthy with reason `BadKubeconfig`; the probe client ignores environment proxies and dials through `netguard.Dialer`, so a hostname resolving to a blocked address fails the health check.
  - Discover cluster version, ping API server.
  - Set status.phase (Unknown/Healthy/Unhealthy), status.message, status.lastCheckTime.
  - Report Healthy condition.
  - Requeue on interval (2 minutes). Status-only updates never trigger another probe; spec changes and annotation nudges still reconcile immediately, including after a slow or failed health check. A created or changed kubeconfig Secret also re-checks the clusters that use it at once, so a new registration never waits for the timer because its Secret was not cached yet.

### NetworkCaptureReconciler
- **Status:** Implemented (Phase 2 Foundational + Phase 2 Implementation + Phase 7 US5 concurrency/failure detection + Phase 6 US4 retention/expiry); the dashboard UI is built. Retention's file-cleanup call to the sidecar has both a real caller and a real callee end to end (the sidecar's UID-bound file `DELETE` route + `CaptureClient.DeleteCaptureFile`) — see "Retention / TTL-based expiry" below, including the bounded best-effort cleanup budget that keeps a persistently unreachable sidecar from blocking the CR delete.
- **Responsibility:** Manage NetworkCapture CRD lifecycle — transition Pending → Running → Completed/Failed → Expired, inject capture sidecar, call sidecar control endpoint, monitor progress, enforce retention.
- **Key dependencies:**
  - `SidecarCaptureClient interface` — abstracted mTLS client to sidecar's `:9091` HTTP endpoints; injected for testability; production impl in `operator/internal/agent/sidecar_capture.go`. Four methods: `StartCapture`, `StopCapture`, `GetCaptureStatus`, `DeleteCaptureFile` (the last added for retention; see below).
- **Reconcile state machine:**
  - **Terminal phases (Completed, Failed):** no further lifecycle reconciliation, but still subject to the retention pass (`reconcileRetention`) described below — Kubernetes has no built-in TTL GC for custom CRDs, so this reconciler is the only enforcement of FR-007.
  - **Expired:** retried directly through `expireCapture` (file cleanup + CR delete) — reaching this phase on a still-existing object means a previous expiry attempt's CR deletion didn't land (e.g. an apiserver hiccup).
  - **Pending → Running:** Verify target GameServer exists and has `spec.capture.enabled = true`; enforce the concurrency lock (see "Edge cases" below); inject capture sidecar ephemeral container if not already present; record the observed Pod UID on the NetworkCapture (`gameplane.local/capture-pod-uid` annotation, used by the Running-phase health check below); call `SidecarClient.StartCapture()` with spec filter/maxDuration/maxSize; transition to Running; requeue every 5s to poll sidecar
  - **Running:** Before polling the sidecar, check retention (safety net, see below), then Pod health (see "Edge cases" below); if healthy, poll `SidecarClient.GetCaptureStatus()` every 5s; update `status.packetsWritten`, `status.bytesWritten`, `status.message`; once sidecar reports phase=Completed or phase=Failed, transition NetworkCapture phase and record `status.completionTime`
  - **Failure detection:** Pod-health checks (below) run before every sidecar poll; additionally, if GetCaptureStatus itself returns an error (sidecar unreachable), fail capture with reason `failed` and a descriptive message; if status.phase=Failed from sidecar, transition to Failed immediately
  - **User-requested stop:** see "Network capture stop flow" below.
- **Network capture stop flow (F-259; maintainer decision 2026-09-25):** The API never writes a capture's terminal phase. `POST :capture-stop` and `:capture-disable` only set the `gameplane.local/stop-requested` annotation (value: RFC3339 UTC time of the first request; set only if absent, so a repeat stop is a no-op). No CRD schema change. On reconcile, a NetworkCapture carrying the annotation in a non-terminal phase is handled before any other branch (`completeRequestedStop`):
  - **Pending (or not yet reconciled):** the Pending branch starts the sidecar before its own status write, so a stop request landing in between can leave the object Pending while the sidecar captures. The capture is completed directly with `message="stopped by user request"` and `SidecarStopped=True` (reason `never_started`), with no stop call, when there is evidence it never reached a sidecar: the `gameplane.local/capture-pod-uid` annotation is absent (it is persisted before `StartCapture`), the game pod `<gs>-0` is NotFound, has a different UID or is not in phase Running, or `SidecarClient.GetCaptureStatus()` returns 404 or `agent.ErrCaptureClientDisabled` (no mTLS). If the status call succeeds the sidecar is stopped exactly as in the Running case (reason `stopped`). Any other status error (timeout, 5xx, briefly unreachable pod) is returned for a requeue with backoff, bounded to 2 minutes after the stop-request time in the annotation (`pendingStopUnreachableTimeout`); after that a best-effort stop is sent and the capture completes, recording `SidecarStopFailed` if the stop fails, so an unreachable sidecar can never hold the GameServer's capture lock indefinitely.
  - **Running:** `SidecarClient.StopCapture()` is called first (the sidecar's `/stop` is synchronous and closes/flushes the PCAPNG), then the final packet/byte counts are refreshed from `GetCaptureStatus()` (best effort), the GameServer's `status.capture.activeCapture` lock is released and the capture is set to Completed with `message="stopped by user request"` and `SidecarStopped=True` (reason `stopped`). A failed sidecar stop still completes the capture and records `SidecarStopFailed=True`, except a `503` whose body says the capture is still finalizing (another path, such as the duration timer, is still closing the file): then the capture stays Running and the stop is retried after 2 s (`stillFinalizingRetryAfter`), bounded like the Pending case by `pendingStopUnreachableTimeout` after the stop-request time, so a half-written file is never offered as Completed and the lock is still released in the end.
  - **Capture disabled on the GameServer:** `GameServerReconciler.stopActiveCaptures` also only sets the annotation (if absent) on every Pending/Running capture of that server and clears `status.capture.activeCapture`; it never writes a capture's phase. Completion goes through the same path above.
    An unobserved server generation or a previously ready or active capture triggers a live namespace list so a disable takes effect even if the cache is behind. Once disabled and settled, each heartbeat looks up pending stop candidates by owner UID in the manager cache. The operator reads each candidate live and checks the capture UID, owner, phase and prior stop request. Before patching it verifies the live server UID, generation and disabled setting. An optimistic lock protects the patch against another change to the capture.
  - The annotation is left in place as a record; Completed/Failed/Expired captures ignore it. The watch is the plain `For(&NetworkCapture{})` with no predicates, so the annotation (metadata) update triggers a reconcile.
  - Why: before F-259 the API patched `phase=Completed` itself and the operator stopped the sidecar afterwards, so a client that downloaded as soon as it saw Completed hit the sidecar while it still held the capture as running and got a 409. Completed now always means the file is downloadable, and the API download handler only checks the phase.
  - **Rolling-upgrade fallback:** a Completed capture with `message="stopped by user request"` and no `SidecarStopped` condition (written by a pre-F-259 API or a pre-F-259 operator's capture-disable path) still gets exactly one `StopCapture` call, guarded by `SidecarStoppedCondition`. A still-finalizing `503` there is retried the same way (every 2 s, up to `pendingStopUnreachableTimeout` after the capture's completion time) before `SidecarStopFailed` and `SidecarStopped` are recorded.
- **Default filter (FR-003):** when `spec.filter` is nil or empty, the reconciler builds the filter it sends to `StartCapture` from the GameServer's template (`networkcapture_filter.go`): one `<tcp|udp> port <containerPort>` term per advertised port (`advertise: true`), in template order, duplicates dropped, joined with `or`. A port with no protocol is TCP. When the template advertises no port, or the template is missing, the capture goes `Failed` with a message and the sidecar is never called. The sidecar keeps refusing an empty filter, so a capture never records unfiltered traffic. A filter set on the capture is sent unchanged.
- **Ephemeral container injection:** Inject into game pod's spec.ephemeralContainers subresource with:
  - **Name:** "capture"
  - **Image:** operator CLI flag `--capture-sidecar-image` (default `ghcr.io/gameplanepanel/gameplane/capture-sidecar:dev`)
  - **TargetContainerName:** "game" (shares pid/network/ipc namespaces with the game container for packet capture)
  - **VolumeMounts:**
    - `captures` (emptyDir pre-provisioned by gameserver_controller.go) mounted at `/tmp/captures` (read-write)
    - `agent-tls` (Secret holding agent mTLS cert+key+CA) mounted at `/etc/tls` (read-only); certs passed via env vars below
  - **Environment:**
    - `TLS_CERT_FILE=/etc/tls/tls.crt`: the sidecar's serving certificate
    - `TLS_KEY_FILE=/etc/tls/tls.key`: its private key
    - `TLS_CA_FILE=/etc/tls/ca.crt`: CA bundle for verifying the caller's client certificate
    - `CAPTURE_VOLUME_BUDGET_BYTES`: 90% of the 1 GiB `captures` volume
    - `GAMEPLANE_SERVER_UID`: the owning GameServer UID
  - **SecurityContext:**
    - `RunAsNonRoot: true`, with `RunAsUser: 65532`; also `SeccompProfile: RuntimeDefault`
    - `AllowPrivilegeEscalation: true` — **CRITICAL:** Must be true for file capabilities (CAP_NET_RAW/CAP_NET_ADMIN via setcap on the capture binary) to work. Kernel only honors setcap'd capabilities on exec when no_new_privs is off; combined with Capabilities.Drop: ["ALL"]/Add: ["NET_RAW"] below, the container starts with zero effective capabilities but the setcap'd binary gains CAP_NET_RAW at exec time
    - `ReadOnlyRootFilesystem: true` — mounts /tmp/captures and /etc/tls as the only writable paths
    - `Capabilities: Drop: ["ALL"], Add: ["NET_RAW"]` — Drop ALL empties the process's effective capability set (no ambient capabilities are set either). Drop ALL alone would also empty the *bounding* set, which makes the kernel refuse to grant the setcap'd binary's file capability at execve (EPERM) — so NET_RAW is re-added to keep it in the bounding set. The grant itself still comes from the binary's file capability (setcap cap_net_raw+ep) at exec, never from this Add alone.
  - The capture image uses `Always` when its exact reference is listed in `--always-pull-image`. Otherwise Kubernetes assigns the pull policy for the image.
- **Concurrency enforcement:** see "Edge cases" below.
- **mTLS client reuse:** `operator/internal/agent/sidecar_capture.go`'s `CaptureClient` reuses the agent's existing mTLS http.Client (same CA cert/client cert/private key material) and addresses the sidecar via Service DNS: `https://<gs>-agent.<ns>.svc.cluster.local:9091`
- **Not implemented (planned for later phases):**
  - Network-partition recovery (a capture that outlives a transient loss of connectivity to the sidecar, rather than being failed outright) — no US claims this; today any sidecar-unreachable error fails the capture

#### Retention / TTL-based expiry (Phase 6 / US4)

- **Effective TTL resolution (`effectiveRetentionSeconds`, `clampRetention`):** a capture's TTL is `spec.ttlSecondsAfterFinished` when set, else the reconciler's `CaptureDefaultRetentionSeconds`, clamped to `CaptureMaxRetentionSeconds` either way. Those two `int32` reconciler fields are set in `operator/cmd/main.go` from the `--capture-default-retention-seconds` / `--capture-max-retention-seconds` flags (defaults 86400 / 604800); when left at their zero value (e.g. a test constructing the reconciler directly) they fall back to this file's own package constants `defaultCaptureRetentionSeconds = 86400` (24h) and `maxCaptureRetentionSeconds = 604800` (7 days) — the same values ratified in `specs/done_003-network-capture-sidecar/data-model.md` and already enforced as `NetworkCaptureSpec.TTLSecondsAfterFinished`'s own `kubebuilder:validation:Minimum=60`/`Maximum=604800` ceiling, so a value that reaches this arithmetic has, in the normal path, already been bounded by the apiserver. `clampRetention` is a defensive backstop for a hand-applied or legacy object, not the primary enforcement mechanism.
- **Expiry boundary (`captureExpiresAt`, `captureIsExpired`):** `expiresAt = anchorTime + ttlSeconds`; expired iff `expiresAt.Before(now)` — a **strict** less-than, matching data-model.md's documented transition condition `completionTime + ttl < now()`. A capture whose `now` lands exactly on `expiresAt` is not yet expired. `anchorTime` is `status.completionTime` for a terminal capture; a nil anchor (no completionTime yet) never expires (`captureExpiresAt` returns the zero `time.Time`, and `captureIsExpired` treats a zero `expiresAt` as never-expired).
- **Terminal-phase pass (`reconcileRetention`):** on every reconcile of a Completed/Failed capture, computes `expiresAt` from `status.completionTime`; if not yet expired, requeues at exactly `expiresAt.Sub(now)` — the exact remaining TTL, not a blind fixed poll, so expiry lands close to on time without a hot requeue loop. `retentionPollInterval` (60s, matching research.md's proposed interval and BackupSchedule's cadence) is used only as a backstop when `completionTime` is unexpectedly nil, which should not happen for a capture this reconciler itself transitioned to a terminal phase.
- **Running-phase safety net (`expireStuckRunningCapture`):** a capture that never reaches a terminal phase on its own (e.g. the sidecar stops reporting without actually finishing) would otherwise poll forever, since TTL is normally anchored to `completionTime`. The Running branch additionally anchors to `status.startTime` and, once that window elapses, force-stops the capture on the sidecar (best-effort — the sidecar may already be gone), clears the GameServer's active-capture pointer, sets a `RetentionStopFailed` condition if the stop call errored, and falls through to the same `expireCapture` path a terminal capture uses — this is checked *before* the pod-health/`GetCaptureStatus` poll, so a stuck-and-expired capture never reaches the sidecar for a status check first.
- **Expiry** (`expireCapture`) first records `Expired` and a completion time. The operator sends `DELETE /v1/targets/{serverUID}/captures/{name}/uids/{captureUID}/file` to the sidecar. A 404 from an older sidecar cannot confirm removal. Record `FileCleanupFailed` and retry every 30 seconds for up to five minutes. After that budget the operator deletes the CR even if file removal is unconfirmed. Check retained storage separately.

#### Edge cases (Phase 7 / US5)

- **Concurrency lock lives in the reconciler, not the API.** `api/internal/handlers/capture_start.go`'s `captureStart` handler does check `status.capture.activeCapture` / the server's own NetworkCaptures before creating a CR (`hasActiveCapture`), and rejects with HTTP 409 when it finds one — but that check is a best-effort fast path only, not the lock. Two concurrent `POST :capture-start` requests can both read "no active capture" and both pass that check before either has created its NetworkCapture CR, since there is no compare-and-swap between the API's read and its `CreateNetworkCapture` call: an HTTP handler has no way to hold a lock across the two Kubernetes API calls that would need to be atomic (list-then-create), and even if it could, only a single API replica's in-process lock would be enforced — a second API pod behind the same Service knows nothing about it. NetworkCaptureReconciler is the only place both requests' resulting CRs are guaranteed to be reconciled through a single, serialized queue (controller-runtime processes one object per workqueue item, and a List+decide+Update within one Reconcile call is effectively atomic against another Reconcile of a different object racing it into the same decision), so it is the sole point that can actually guarantee "exactly one Running capture per GameServer" rather than merely making the common case fast. On the Pending→Running transition, the reconciler lists every Pending/Running NetworkCapture for the same `spec.serverRef.name` (including its own not-yet-persisted Pending state) and keeps only the earliest-created one (by `creationTimestamp`, tie-broken by object name for entries created within the same timestamp resolution); every other one is failed immediately with condition reason `capture_already_in_progress` and never gets an ephemeral container or a sidecar `/start` call. The API's check exists purely so the ordinary case — no race — gets a fast 409 without ever creating a CR that would just be failed a moment later; it is documented in `api/internal/handlers/capture.go` as a fast path with an explicit pointer back to this section.
- **Pod restart / eviction detection.** The reconciler records the observed game Pod's UID on the NetworkCapture (`gameplane.local/capture-pod-uid` annotation) at the moment it starts the capture — not a new CRD status field, to avoid a schema/codegen change for what is pure internal bookkeeping. On every Running-phase reconcile, before trusting the sidecar's reported status, the reconciler re-fetches the game pod (`<gs>-0`): if it's gone (`NotFound`), or present but its UID no longer matches the recorded one (the StatefulSet rebuilt a pod with the same name after a delete/eviction), the capture transitions straight to Failed with condition reason `PodRestarted`, skipping the sidecar poll entirely — a dead or replaced sidecar can't answer `GetCaptureStatus` meaningfully anyway, and a same-named replacement pod would otherwise surface as a misleading "capture not found" from the sidecar client rather than the real cause. `NetworkCaptureReconciler.mapPodToNetworkCaptures` watches game Pods directly (label-based lookup, since the Pod is owned by its StatefulSet, never by a NetworkCapture, so `Owns()` would never fire) and enqueues the Running NetworkCapture immediately on the delete/recreate event rather than waiting for the next 5s poll. Either way, the terminal transition clears the parent GameServer's `status.capture.activeCapture`, same as any other Failed/Completed transition.
- **Sidecar crash, no retry.** On the same Running-phase pre-poll check, the reconciler also inspects the pod's `status.ephemeralContainerStatuses` entry for the capture container: if it reports `State.Terminated` with a non-zero exit code while the pod itself is still present and its UID unchanged (i.e. the game container is fine, only the sidecar process died), the capture is failed with condition reason `SidecarCrashed`. There is no retry path — Terminal phases (Completed/Failed/Expired) short-circuit at the top of `Reconcile` before any further work, so a crashed capture stays Failed; starting a fresh capture requires the caller to issue a new `POST :capture-start`, which is deliberate (mid-capture state on the sidecar side, e.g. a partially-written PCAPNG file, cannot be safely resumed).

### Sidecar client (operator/internal/agent/sidecar_capture.go)

- **`SidecarCaptureClient interface`** — injected into NetworkCaptureReconciler; abstracts mTLS communication with capture sidecar's `:9091` HTTP control endpoint (testable; tests inject a stub)
  - `StartCapture(ctx, namespace, serverName, captureID, serverUID, captureUID string, filter *string, maxDurationSeconds, maxSizeBytes int64) error` — POST `/captures/{id}/start` on sidecar
  - `StopCapture(ctx, namespace, serverName, captureID, serverUID, captureUID string) error` — POST `/captures/{id}/stop` on sidecar
  - `GetCaptureStatus(ctx, namespace, serverName, captureID, serverUID, captureUID string) (phase string, packetsWritten, bytesWritten int64, message string, err error)` — GET `/captures/{id}/status` on sidecar; polls current state during Running phase
  - `DeleteCaptureFile(ctx, namespace, serverName, captureID, serverUID, captureUID string) error` — added for retention (Phase 6 / US4); removes a capture's backing PCAPNG file once its TTL elapses. Implemented end to end: `CaptureClient.DeleteCaptureFile` (`operator/internal/agent/sidecar_capture.go`) calls `DELETE /v1/targets/{serverUID}/captures/{id}/uids/{captureUID}/file` on the sidecar. Success on 204 or 410 (already absent), a distinguishable error on 409 (still running); a 404 can come from an older sidecar and is retried.
- **`CaptureClient struct`** — production implementation of SidecarCaptureClient
  - `NewCaptureClient(agent *Client) *CaptureClient` — factory; reuses agent's existing mTLS http.Client (same CA cert/client cert/private key material)
  - `Disabled bool` flag — set to true if no mTLS material provided (graceful degradation). All four methods return `ErrCaptureClientDisabled` when it is set, so no start, stop or file deletion is reported without the sidecar's confirmation.
  - URLs built from `https://<serverName>-agent.<namespace>.svc.cluster.local:9091/captures/<captureID>/start` and `.../stop` (service DNS, cluster-internal mTLS endpoint)
  - All errors wrapped with `%w` per CLAUDE.md rule 6

### Helper Reconcilers & Utilities

- **agent_certs.go:** Per-GameServer server cert from the agent CA of a release before spec 057, for servers that have not moved to the install CA (see install_certs.go). The `<gs>-agent-tls` Secret is reused only when the GameServer controls it, its cert is fresh, covers the expected SANs, carries the current CA fingerprint annotation, is signed by the current agent CA, holds a `tls.key` that is the cert's own private key (the pair the agent loads), and holds a `ca.crt` equal to the current CA. A Secret this GameServer does not control is never reused or overwritten: the reconcile fails, a Warning event `AgentTLSSecretNotOwned` is emitted (no Secret contents), and the Secret is left untouched until it is deleted or renamed. Any other owned Secret that fails these checks is reissued.
- **install_certs.go:** certificates of a server's own parts from the install CA (`InstallCertificates`, spec 057): `<gs>-agent-tls` and `<gs>-capture-tls`, ECDSA, 90 days, one identity each (part, namespace, server), and the certificates of archive workers and diagnostic capture Pods. A new server starts on the install CA. A server whose agent certificate comes from the old agent CA stays on it (agent_certs.go) until the running agent answers `Gameplane-Caller-Check: true` on `/v2/pods/{uid}/identity`; then one update replaces certificate, key and `ca.crt`. Without the old CA Secret it moves at once. The ownership rule of agent_certs.go applies.
- **server_certs_watch.go:** on the leader, every 15 seconds, compares the certificates of each game server in the managed namespaces with the install CA. It wakes the reconcile of a server whose certificate is of another CA, ends soon or is valid for too long, and writes the ConfigMap `gameplane-pki-servers` (`generation`, `behind`, `behindTotal`), which a replacement of the CA waits for. A server whose Secrets cannot be read counts as behind. `followInstallCA` renews the existing certificates before anything can refuse the server, so one with an invalid configuration follows too; a missing Secret is only written once the configuration is valid.
- **servercerts.go:** collector for `gameplane_pki_server_certificate_not_after_seconds{server_namespace,server,role}`, read on each scrape from the cached Secrets of each GameServer (roles `agent`, `capture`, `tunnel`). A Secret the GameServer does not control is left out.
- **partcerts.go:** collector for `gameplane_pki_certificate_not_after_seconds{role,secret}` and `gameplane_pki_ca_not_after_seconds`, read on each scrape from the ConfigMap `gameplane-pki-status` of the certificate issuer. The issuer (`pki/issuer`) runs in the Pod `gameplane-pki`, because it may create Secrets in the release namespace and the operator must not. Absent until its first pass.
- **legacy_certs.go:** `LegacyReporter` runs on the leader and writes every 15 seconds, when something changed, what still depends on the agent CA of an older release into the ConfigMap `gameplane-pki-legacy`, and counts it in `gameplane_pki_legacy_dependents{role}`.
- **agent_rbac.go:** Create per-GameServer ServiceAccount + Role for the agent sidecar (used to verify token).
- **api/internal/kube/capture.go:** Kubernetes client helper methods on `*Client` for NetworkCapture CRD operations (API-tier use):
  - `(*Client) CreateNetworkCapture(ctx, ns, captureID, serverName string, serverUID types.UID, filter *string, maxDuration *metav1.Duration, maxSize *resource.Quantity, ttlSecondsAfterFinished *int32, allowedBackend ...string) (*NetworkCapture, error)` — creates NetworkCapture CR with Pending phase; sets ownerRef for cascade delete
  - `GetNetworkCapture(ctx, ns, name string) (*NetworkCapture, error)` — fetches by namespace/name; returns nil if not found
  - `ListNetworkCaptures(ctx, ns, serverName string) ([]NetworkCapture, error)` — lists all captures in namespace; filters by spec.serverRef.name on client side
  - `DeleteNetworkCapture(ctx, ns, name string, expected ...types.UID) error` — deletes NetworkCapture by namespace/name, with an optional UID precondition
  - `StopNetworkCapture(ctx, ns, name string, expected ...types.UID) (*NetworkCapture, error)`: sets the stop-requested annotation (see "Network capture stop flow")
- **metrics.go:** Prometheus collectors — GameServerCollector (count by phase), GameServerIdleCollector (idle servers by state), BackupCollector (count by phase).
- **metrics_fleet.go:** collectors reading the same cache: `gameplane_gameserver_phase{server_namespace,server,template,phase}` (1, current phase only), `gameplane_restores{phase}`, `gameplane_restore_last_failure_timestamp_seconds{server_namespace,server}`, `gameplane_clusters{phase}` (registered only with `--remote-clusters`), `gameplane_backup_schedule_{last_run,last_success,next_run}_timestamp_seconds` `gameplane_backup_schedule_last_run_succeeded` (whether the newest Backup succeeded) and `gameplane_backup_schedule_suspended`, labelled `{server_namespace,schedule,server}` (unset times are absent, as is the next run of a suspended schedule), and `gameplane_operator_build_info{version}`.
- **retention.go:** Backup retention logic — parse keep-* rules, identify excess backups for deletion.
- **restic_summary.go:** Parse restic container logs, extract final JSON summary (snapshot ID, bytes processed, bytes added).
- **semver.go:** Descending semantic-version ordering helper.
- **helpers.go:** Shared utilities (upsertCondition, condition comparison, template watch and RCON helpers).
- **gameserver_condition_args.go:** `deriveConditionArgs` rebuilds `status.conditionArgs` from the final GameServer conditions on every `reconcileStatus` pass (the values each reason's English message interpolates); `setConditionArgs` maintains the entries written out of band; `provisioningArgs` reads the pod's container states for CrashLoopBackOff and ContainerExited.
- **hack/condition-ids (generator):** `go run ./hack/condition-ids -app ../i18n/locales/en/app.json` writes every `condition.<type>.<reason>` id from its table into the English reference (`make i18n-sync`); `-check` (run by `make check-i18n`) reports drift and exits 1. Its coverage guard parses the non-test controller sources with `go/parser` and fails when a reason literal they set has no table entry, or when a non-dynamic table reason is set nowhere; it reports the mismatch rather than editing the table. Rows marked dynamic (Backup `Pending`/`Running`, which come from the phase string) are exempt from the second check.

### Security overrides and the root hold

`security_overrides.go` resolves `GameServer.spec.security` over the template's `spec.security` into the desired values (`status.security.desired`) and encodes them on the pod: game container `runAsUser`/`runAsGroup`, pod `fsGroup`, and pod `fsGroupChangePolicy` (`Always` for `EveryStart`, `OnRootMismatch` for `OnlyWhenWrong`) only when `fsGroup` applies. The applied values are read back from the annotation `gameplane.local/security-applied-observed`, which the reconciler copies from the pod template once the pod's volumes are set up. `status.security.pending` is true when applied and desired differ. Overrides take effect at the next start: `baselineRenderInputs` (`gameserver_template_revision.go`) excludes `spec.security`, so saving an override never rewrites a running pod, and a template rollout on a suspended or sleeping server refreshes the values at its next start.

The root hold is decided in `security_settings.go`. The operator reads the ConfigMap `gameplane-security-settings` (key `allowRootOverrides`) in `GameServerReconciler.ControlPlaneNamespace`, set from `--control-plane-namespace`. The read is from the informer cache and fails closed: an empty namespace, a missing ConfigMap or key, or any value other than `"true"` means off. A map function on the ConfigMap watch re-reconciles the servers that hold root overrides when the value changes. While the setting is off, a stopped server holding a root override keeps zero replicas and gets condition `SecurityAllowed=False` with reason `RootOverrideDisallowed`. The hold is checked before `reserveWakeStart` in `gameserver_idle.go`, so a held server takes no wake slot. A running server is not touched. The operator only reads the ConfigMap. Helm creates it and the API updates it.

## External interface / contracts

### Entry point: `cmd/main.go`

**CLI flags:**

| Flag | Type | Default | Purpose |
|------|------|---------|---------|
| `--metrics-bind-address` | string | `:8080` | Prometheus metrics endpoint address, mTLS for the role `monitoring` only. Without `--pki-namespace` (local runs) the endpoint is off. |
| `--health-probe-bind-address` | string | `:8081` | Liveness/readiness probes address. |
| `--leader-elect` | bool | `false` | Enable leader election (multi-replica deployments). |
| `--agent-image` | string | `ghcr.io/gameplanepanel/gameplane/agent:dev` | Container image for injected agent sidecar. |
| `--agent-image-pull-policy` | string | `` | ImagePullPolicy override (Always/IfNotPresent/Never); empty leaves unset. |
| `--always-pull-image` | string, repeatable | none | Pull matching agent, sentinel, tunnel and capture image references on every container start, including file, archive and diagnostics workers. Agents match their selected image after GameTemplate overrides and use `--agent-image-pull-policy` for other references. Game containers retain their normal Kubernetes pull policy. |
| `--config-init-image` | string | `controller.DefaultConfigInitImage` | Init container for rendering config files onto data volume. |
| `--restic-image` | string | `controller.DefaultResticImage` | restic backup/restore Job image. |
| `--backup-preparation-timeout` | duration | `10m` | Maximum preparation before copy authorization. |
| `--backup-quiesce-timeout` | duration | `5m` | Live quiesced Restic copy budget; drainage precedes save-on. |
| `--backup-csi-capture-timeout` | duration | `10m` | CSI capture budget before terminal invalidation. |
| `--backup-hard-same-node` | bool | `false` | Require the observed game node instead of preferring it. |
| `--backup-job-backoff-limit` | int64 | 2 | BackoffLimit of restic backup/restore Jobs; must be >= 0. |
| `--backup-job-active-deadline-seconds` | int64 | 86400 | ActiveDeadlineSeconds of restic backup/restore Jobs; must be > 0. |
| `--sentinel-image` | string | `controller.DefaultSentinelImage` | Wake-on-connect sentinel container image. |
| `--tunnel-frp-image` | string | `controller.DefaultTunnelFrpImage` | frp tunnel client container image. |
| `--tunnel-tailscale-image` | string | `controller.DefaultTunnelTailscaleImage` | Tailscale tunnel client container image. |
| `--tunnel-playit-image` | string | `controller.DefaultTunnelPlayitImage` | Playit tunnel client container image. |
| `--agent-log-level` | string | `` | Log level (debug/info/warn/error) injected into agent as GAMEPLANE_LOG_LEVEL; empty skips. |
| `--module-namespace` | string | `gameplane-system` | Namespace where ModuleSource credential Secrets live. |
| `--module-configmap-namespace` | string | value of `--module-namespace` | Namespace for uploaded bundles and published translation ConfigMaps. A combined chart installation sets this to the native API's credentials namespace. |
| `--game-namespaces` | string | `gameplane-games` | Comma-separated managed game namespaces included in the Secret cache; requires matching namespace RBAC. Empty or malformed entries fail startup. Namespace changes require restart. |
| `--module-local-root` | string | `` | Base directory for local-type ModuleSources; empty disables local sources. |
| `--agent-ca-bundle` | string | `` | CA cert from before the install CA, for agents that have not moved. The file may be missing. Without `--pki-namespace` it is the only trust. |
| `--agent-client-cert` | string | `` | Client cert from before the install CA, presented to agents that list only the old CA. |
| `--agent-client-key` | string | `` | PEM-encoded private key for agent client cert. |
| `--agent-ca-secret-name` | string | `gameplane-agent-ca` | Name of the Secret with the old agent CA cert+key. Missing on an install made after spec 057. |
| `--agent-ca-secret-namespace` | string | `gameplane-system` | Namespace of agent CA Secret. |
| `--pki-namespace` | string | `` | Release namespace of the certificate issuer `gameplane-pki` (spec 057). The operator reads its own certificate, the install CA and the issuer's status there, and signs the certificates of game servers with that CA. Empty keeps the agent CA from before. The chart always sets it. |
| `--pki-ca-secret-name`, `--pki-ca-secret-namespace` | string | `` | Secret with a CA of your own (`ca.crt`, `ca.key`), only read. Empty name: `gameplane-ca`. Empty namespace: `--pki-namespace`. |
| `--pki-certificate-lifetime` | duration | `2160h` (at least 1h) | Lifetime of the certificates of game servers. |
| `--pki-renew-before` | duration | `720h` (at most half the lifetime) | Time left at which one is renewed. |
| `--control-plane-namespace` | string | `gameplane-system` or `POD_NAMESPACE` env | Namespace containing remote cluster kubeconfig Secrets. The native chart passes the API credentials namespace. |
| `--game-data-storage-class` | string | `` (cluster default), or `GAMEPLANE_GAME_DATA_STORAGE_CLASS` env | StorageClass name for game server data volumes (PVC.spec.storageClassName). Empty value is a no-op, preserving pre-feature behavior. Overridable per-GameServer or per-template; precedence chain: GameServer.spec > template.spec > this flag > cluster default. Applied on PVC creation only, never mutated on existing PVCs. |
| `--game-ingress-policy` | bool | `true` | Reconcile per-GameServer ingress NetworkPolicy. |
| `--game-ingress-from-cidr` | strings | `0.0.0.0/0` | Source CIDR(s) admitted to game ports; repeatable; canonical form enforced. |
| `--game-ingress-from-selector` | JSON, repeatable | none | In-cluster peer (NetworkPolicyPeer with a non-empty `namespaceSelector` and `podSelector`, no `ipBlock`) admitted to game ports, for a gateway pod on a CNI that does not match pods against CIDRs. An invalid value fails startup. |
| `--probe-ingress-policy` | bool | `false` (chart: `networkPolicies.probeIngress.enabled`, default `true`) | Reconcile the per-GameServer `<gs>-probes` NetworkPolicy; when false, the operator ensures it is absent. |
| `--probe-ingress-from-cidr` | strings | `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `169.254.0.0/16` | Kubelet source CIDR(s) admitted by `<gs>-probes`; repeatable; canonical form enforced. |
| `--address-manager` | string | `none`, or `GAMEPLANE_ADDRESS_MANAGER` env | Load-balancer address-manager flavor (metallb, cilium, or none). Validated at startup; controls how spec.networking.addressPool / .address preferences are translated onto the Service. |
| `--metallb-namespace` | string | `metallb-system` | Namespace MetalLB's CRDs (IPAddressPool) are looked up in, for the direct pool-existence check backing the AddressAssignment condition. |
| `--backup-export-ttl` | duration | `1h` (must be 1m to 24h) | Lifetime of one BackupExport worker when `spec.ttlSeconds` is unset; also the Pod's active deadline. Helm `backups.exportTTL`. |
| `--backup-upload-staging-storage-class` | string | `` (cluster default class) | StorageClass for the staging PVC an upload restore is unpacked and checked on. Empty picks the alphabetically first StorageClass annotated as default; with neither, upload restores fail before the server stops. Helm `backups.uploadStagingStorageClass`. |
| `--backup-pre-restore-recovery-point` | bool | `true` | Save target data before overwrite. A panel Restic restore requires the target's approved writable destination. Direct Restores without panel pins keep the source default. Uploads can proceed without an available unpinned destination. Helm `backups.preRestoreRecoveryPoint.enabled`. |
| `--backup-pre-restore-recovery-point-keep-days` | int | `7` (0 to 3650) | Days before the operator forgets a recovery point from its repository; 0 keeps them. Helm `backups.preRestoreRecoveryPoint.keepDays`. |
| `--capture-enabled` | bool | `false` | Enable the network capture feature cluster-wide. When false, capture capability is disabled and cannot be enabled per-GameServer. |
| `--capture-default-retention-seconds` | int64 | `86400` | Default retention period (seconds) for completed captures; applied when spec.capture.retentionSeconds is not set. 24-hour default. |
| `--capture-max-retention-seconds` | int64 | `604800` | Maximum retention period (seconds) for captures; clamps any higher retention request. 7-day default, a storage-limitation-informed constraint. |
| `--capture-default-max-duration-seconds` | int64 | `300` | Default maximum duration (seconds) for a single capture when the request does not provide an explicit `maxDuration`. 5-minute default. |
| `--capture-default-max-size-bytes` | int64 | `5368709120` | Default maximum file size (bytes) for a single capture when the request does not provide an explicit `maxSize`. 5 GiB default. |
| `--capture-sidecar-image` | string | `ghcr.io/gameplanepanel/gameplane/capture-sidecar:dev` | Container image for the network capture sidecar injected when capture is enabled. |
| `--restricted-workloads` | bool | `false` | Require compatible nonroot templates and render Restricted game workloads. |
| `--allow-image-default-user` | bool | `false` | With `--restricted-workloads`, run a server that sets no run-as user as its image's default user instead of refusing it. |
| `--agent-token-expiration-seconds` | int64 | `3600` (600 to 3600) | Lifetime of the projected agent token. |
| `--remote-clusters` | bool | `true` | Watch registered clusters and their kubeconfig credentials. |
| `--wake-start-limit` | int | `0` (0 to 128) | Concurrent idle cold starts across the fleet; 0 disables admission. |
| `--files-idle-timeout` | duration | `10m` | Remove a stopped server's file-only pod after this long without a file operation. |
| `--agent-max-upload-bytes` | int64 | `0` | Upload size limit passed to every agent; 0 keeps the agent default (20 GiB). |
| `--allowed-image-registry` | string, repeatable | none | Registry hosts or prefixes game and agent images may use. |
| `--port-pool`, `--port-pool-template` | string, repeatable | none | Port pools (`<pool>=<first>-<last>`) and the templates that draw from them (`<template>=<pool>`). |
| `--template-hostname` | string, repeatable | none | Default player-facing hostname per template (`<template>=<hostname>`). |
| `--game-workload-policy` | JSON | `` | Game worker pool and per-game resource bounds. |
| `--auxiliary-worker-pool` | string | `` (game worker pool) | `key=value` node label and taint for service wakers and relays. |
| `--agent-resources`, `--sentinel-resources`, `--tunnel-resources`, `--backup-resources` | JSON | `` | ResourceRequirements overrides; see "Auxiliary resource reservations". |
| `--restrict-tunnel-egress` | bool | `false` | Limit tunnel egress to the server's advertised backend ports. |
| `--tunnel-egress-except-cidr`, `--tunnel-egress-allow-cidr` | string, repeatable | private and link-local ranges excepted; none allowed | Provider-port egress exceptions without `--restrict-tunnel-egress`. |
| `--tailscale-max-sessions`, `--tailscale-udp-queue` | int | `128` (1 to 256), `4` (1 to 16) | Tailscale relay flow limits; sessions × (queue + 1) at most 640. |

**Manager configuration:**
- Secret informers use `Cache.ByObject` with the deduplicated union of `--game-namespaces`, `--control-plane-namespace` (only with `--remote-clusters`), `--agent-ca-secret-namespace` and `--module-namespace`. Each entry must be an explicit nonempty DNS-label namespace; wildcard/all-namespace fallbacks are rejected. This includes `Owns(Secret)` and lazy reads. All other resources keep their existing cluster-wide caches. Namespace registration requires configuration, namespace Roles and an operator restart; remote-cluster discovery does not register local namespaces or remote Secret informers.
- CacheSyncTimeout: 5 minutes (extended from default 2m to tolerate slow apiservers on resource-constrained nodes).
- Scheme: includes Kubernetes types, gameplane.local/v1alpha1 types, and CSI VolumeSnapshot types.

### Codegen invariants

After any edit to `operator/api/v1alpha1/*_types.go`:

```sh
make generate && make manifests
```

Regenerates and commits atomically:
- `operator/api/v1alpha1/zz_generated.deepcopy.go` — struct deepcopy methods (includes CaptureConfiguration, CaptureStatus, NetworkCapture, NetworkCaptureList, NetworkCaptureSpec, NetworkCaptureStatus deepcopy functions).
- `operator/config/crd/gameplane.local_*.yaml` — 12 CRD manifests (includes gameplane.local_backupexports.yaml, gameplane.local_dnsrecordsets.yaml, gameplane.local_dnszones.yaml and gameplane.local_networkcaptures.yaml; gameplane.local_gameservers.yaml extended with capture spec/status schemas).
- `operator/config/rbac/role.yaml`: the generated ClusterRole `manager-role`. The other files in `config/rbac/` are hand-maintained.
- `charts/gameplane/charts/gameplane-crds/crds/*.yaml` — the separately published `gameplane-crds` chart (not bundled in the parent chart).
- `charts/gameplane/crd-manifests/*.yaml` — CRD copies the pre-install/pre-upgrade hook applies with `kubectl apply --server-side`.

Forgetting codegen leaves the YAML out of sync with types — CI's `make manifests` verify gate will catch it, but envtest runs will fail mysteriously first.

## Key invariants

1. **Operator is authoritative.** All business logic lives in reconcilers; API is a UX layer that writes CRs. Users can `kubectl apply` and get the same outcome as the dashboard.

2. **No CEL budget overruns.** CRD validation rules (XValidation) in unbounded maps/arrays must include maxProperties/maxItems + maxLength caps, or the apiserver rejects the CRD at install time and envtest panics.

3. **Codegen is mandatory after CRD type edits.** Generated deepcopy + YAML must ship in the same commit as type changes.

4. **CRDs come from the chart's hook, not Helm's `crds/` phase.** When `crds.autoApply.enabled=true` and `api.standalone=false`, a pre-install/pre-upgrade hook Job applies `charts/gameplane/crd-manifests/` with `kubectl apply --server-side --force-conflicts --field-manager=helm`, then a second hook Job waits for the CRDs to be Established and server-side applies the chart's ModuleSources with `helm.sh/resource-policy: keep` (Helm cannot create a release object whose kind does not exist yet). With the hook off, the CRDs are installed separately (the `gameplane-crds` chart) and the ModuleSources are ordinary release objects. Every CRD carries the `gameplane.local/crd-bundle-sha256` stamp written by `make manifests` (`hack/sync-chart-crds.sh`). CRDs remain outside Helm's release-owned resources and survive uninstall.

5. **Agent mTLS is optional but recommended.** Operator boots without `--agent-ca-bundle`/`--agent-client-cert`/`--agent-client-key` (client.Disabled=true); unbound agent calls (stop, legacy quiesce) silently no-op, while pod-bound calls return an error. Production installs should supply all three.

6. **Module sources are immutable once pulled.** Digest pinning (spec.digest) defeats tag moves; version pinning (spec.version) tracks a specific semver. Floating (unset version/digest) tracks latest and re-pulls on ModuleSource refresh.

7. **Backup quiesce fails closed on live transport errors.** With no configured agent client or `quiesce=false`, a copy proceeds raw. With a client enabled, a drained stopped source skips RPC, but an unreachable live agent prevents the copy. A game that explicitly reports quiesce unsupported can continue without claiming it was quiesced.

8. **Remote cluster health checks are non-blocking.** A Cluster with health Unhealthy does not prevent GameServer creation on the local cluster; it surfaces the issue so operators can intervene.

9. **Capture volume is immutable and pre-provisioned.** Every game pod carries a `captures` emptyDir (1 GiB) unconditionally, because Kubernetes pod.spec.volumes is immutable on running pods. This incurs a rolling restart of all existing game pods once on upgrade, regardless of whether capture is ever used. The volume is mounted only on the capture sidecar ephemeral container (injected conditionally based on spec.capture.enabled and cluster-wide `--capture-enabled`), never on the agent or game container.

10. **Capture sidecar uses ephemeral containers, not init/sidecar containers.** Ephemeral containers are added live without restarting the game pod or agent. The capture container mounts the captures and agent TLS volumes and uses the pull policy for its image. The <gs>-agent Service exposes capture port 9091 through a numeric TargetPort. Disabling capture (spec.capture.enabled: false) stops new captures. Kubernetes retains the ephemeral container on the running pod.

11. **Capture TTL-based expiry is implemented (Phase 6 / US4), end to end.** `NetworkCaptureReconciler` reconciles the full Pending → Running → Completed/Failed → Expired lifecycle, including retention: see "Retention / TTL-based expiry" under NetworkCaptureReconciler above for the expiry arithmetic, the requeue-at-exact-remaining-TTL behavior, the Running-phase safety net for a capture that never reaches a terminal phase, and the bounded best-effort cleanup budget that keeps a persistently unreachable sidecar from blocking the CR delete. `SidecarClient.DeleteCaptureFile` (called by the retention pass) has a real production implementation on both sides: the sidecar's UID-bound file `DELETE` route and `CaptureClient.DeleteCaptureFile`.

## Dependencies

**Direct (from go.mod):**

| Module | Version | Purpose |
|--------|---------|---------|
| k8s.io/api | v0.37.4 | Kubernetes core types (Pod, StatefulSet, Service, Job, etc.). |
| k8s.io/apimachinery | v0.37.4 | Kubernetes API machinery (metav1, runtime.Scheme, etc.). |
| k8s.io/client-go | v0.37.4 | Kubernetes client (for exec, logs, discovery). |
| sigs.k8s.io/controller-runtime | v0.25.3 | Reconciler framework (Manager, Builder, Reconciler interface). |
| github.com/GameplanePanel/gameplane/netguard | local | SSRF dial guard (permissive policy for module fetches from private registries), used via bundlefetch. |
| github.com/GameplanePanel/gameplane/bundlefetch | local | OCI client, cosign verify core, git/HTTP/local fetch (spec 043). |
| github.com/GameplanePanel/gameplane/gameversion | local | Custom game version resolver (spec 050). |
| github.com/GameplanePanel/gameplane/gp-module | local | Server access definitions and template validation (spec 039). |
| github.com/GameplanePanel/gameplane/i18n | local | Condition ids and module translation checks. |
| github.com/go-logr/logr | v1.4.4 | Structured logging interface. |
| golang.org/x/sys | v0.51.0 | Linux system calls (tests only). |
| k8s.io/utils | v0.0.0-20260707023825-cf1189d6abe3 | Kubernetes utility helpers. |
| github.com/go-git/go-git/v5 | v5.19.5 | Git operations (clone, fetch) for ModuleSources. |
| github.com/go-git/go-billy/v5 (indirect) | v5.9.2 | VCS filesystem abstraction for go-git. |
| github.com/google/go-containerregistry | v0.22.1 | OCI image operations (push, pull, digest). |
| github.com/kubernetes-csi/external-snapshotter/client/v8 | v8.7.0 | VolumeSnapshot API types. |
| github.com/opencontainers/go-digest (indirect) | v1.0.0 | OCI digest parsing. |
| github.com/opencontainers/image-spec (indirect) | v1.1.1 | OCI image spec types. |
| github.com/prometheus/client_golang | v1.25.0 | Prometheus metrics registration & exposition. |
| github.com/robfig/cron/v3 | v3.0.1 | Cron expression parsing (BackupSchedule). |
| github.com/sigstore/cosign/v3 (indirect) | v3.1.7 | cosign signature verification (module bundles). |
| github.com/sigstore/sigstore-go (indirect) | v1.4.2 | Sigstore trusted-root (TUF) loading for keyless verification (Fulcio roots, certificate chains). |
| golang.org/x/crypto | v0.62.0 | Cryptographic primitives (TLS, X.509). |
| golang.org/x/mod | v0.44.0 | Semantic versioning (semver package). |
| oras.land/oras-go/v2 | v2.7.1 | OCI artifact pull (module bundles). |
| sigs.k8s.io/yaml | v1.6.0 | YAML marshaling (CRD manifests). |

**Indirect:** Transitively pulled by the above (go-logr, crypto libraries, etc.).

## Data & persistence

**State location:** Entirely in CRD status subresources and Kubernetes objects created by the operator.

**No external database.** All persistent state lives in:
- CRD status fields (gameserver.status.phase, backup.status.snapshotID, etc.)
- Created child objects:
  - StatefulSet, Service, PVC (GameServer)
  - ConfigMap (game startup config)
  - Secret (game credentials, RCON password, agent certs)
  - Job (backup/restore restic Jobs)
  - NetworkPolicy (per-GameServer ingress rules)
  - VolumeSnapshot (CSI backups)
  - ServiceAccount, Role, RoleBinding (agent RBAC)

**Backup data:** Stored outside the cluster (S3, B2, restic rest-server, local filesystem). Operator creates the restic Job; destination and credentials come from the repository Secret named by the Backup's or schedule's `repoRef`.

## Security considerations

1. **cosign signature verification:** ModuleSource.spec.verify declares keyed (public key Secret, with an optional Rekor check through `requireTransparencyLog`) or keyless (Fulcio issuer and identity, Rekor always checked) verification. Operator refuses to install bundles with invalid/missing signatures if verify is declared. The OCI client (`bundlefetch/oci`) checks the pulled manifest and every layer against their digests before use, so the verified digest covers the installed content. Signature fetching selects the pull Secret entry matching the source registry hostname (including its port); Docker Hub's docker.io, index.docker.io and registry-1.docker.io aliases may share credentials, with an exact entry taking precedence. An unmatched registry uses anonymous access, never another registry's credentials. Signature fetches dial through the same netguard `IsAllowed` guard as the bundle pull, so a registry cannot redirect them (token realm, DNS rebinding) to metadata or link-local addresses.

2. **SSRF dial guard (netguard):** ModuleSource fetch (git clone, HTTP download) uses netguard's permissive IsAllowed policy — allows self-hosted registries on private addresses (10.0.0.0/8, etc.), but blocks obvious metadata-service endpoints (169.254.169.254). Agent module install (`capabilities.mods.install`) uses strict IsPublic policy, rejecting private IPs.

3. **Agent mTLS:** Operator → agent calls use TLS 1.3 with the operator's own certificate, read from the Secret `gameplane-pki-operator` and held for 30 seconds. The operator checks that the answering certificate names the agent of the server it meant to reach. Agents that have not moved are reached with the client certificate from before the install CA.

4. **Agent RBAC:** Each GameServer gets a unique ServiceAccount + Role (`get`/`patch` on its own `gameservers/status` only). The agent uses the SA token for its status heartbeat; operator calls to the agent are authenticated by mTLS.

5. **Operator Secret boundary:** The generated ClusterRole (`manager-role`) and the chart's operator watch ClusterRole grant no Secret access. Namespace-local Roles grant Secret reads in the same explicit namespace union as the manager cache. Managed game namespace Roles also retain Secret writes for RCON passwords, rendered configuration, restore copies and agent certificates. Non-Secret resource permissions retain their existing scope. The one exception is the chart's `<release>-operator-modreg-key` Role, which grants `get` on the single Secret `gameplane-modreg-curseforge` in the credentials namespace outside the cache union, and the operator reads it uncached through the API reader. `operator/config/rbac/role_namespace.yaml` and `role_secrets.yaml` are hand-maintained development Roles; removing Secret RBAC generation markers prevents regeneration from restoring broad access. **Agent authentication direction:** The operator creates per-GameServer ServiceAccounts, Roles and RoleBindings in managed game namespaces. Agents use their ServiceAccounts to patch their own GameServer status; the operator calls agents over mTLS.

6. **Network policies:** Per-GameServer ingress NetworkPolicy admits only the advertised game ports from declared CIDR(s) (default 0.0.0.0/0, customizable via `--game-ingress-from-cidr`).

7. **Finalizers:** Controllers use ownership and finalizers to ensure cleanup (e.g., Module deletion cascades to GameTemplate; a quiesced Backup's `gameplane.local/backup-finalizer` blocks deletion until the matching unquiesce is sent, so `kubectl delete` can't drop it and leave the game with auto-save off; associated Jobs are reclaimed via ownerReference GC, not a finalizer).

8. **Root hold and security overrides:** A root value (`runAsUser` or `runAsGroup` of 0 or the image default, `fsGroup` of 0) does not start while the cluster's `allowRootOverrides` is off, and the reconciler fails closed on any unreadable or unexpected value. Under `--restricted-workloads`, the effective (desired) values are validated, not the template alone. Backup and restore Jobs take their pod `fsGroup` from the applied value, never from desired.

## Testing & coverage

**Envtest tier (controller-runtime envtest, real Kubernetes API):** Co-located `*_envtest_test.go` files in `operator/internal/controller/`. Tests create CRs, advance reconcilers, assert status fields and child objects. Covers controller logic without kind-cluster overhead.

**Unit tests:** Smaller scope, testing individual functions (e.g., cron parsing, retention logic, restic log parsing).

**Coverage gate:** `operator/.testcoverage.yml` enforces **72% total coverage** (unit + envtest merged). Excludes:
- `cmd/` — main.go + flag/signal wiring.
- `api/v1alpha1/` — mostly generated deepcopy.
- `hack/` — codegen helpers not shipped.

CI run: `make cover` generates merged profile (unit + envtest), `make cover-ratchet` shows per-module headroom.

## References

- **`docs/architecture.md`** — full system architecture, data flow, security boundaries.
- **`docs/security.md`** — auth, RBAC, threat model, pod security.
- **`docs/module-authoring.md`** — OCI bundle format, module.yaml schema, template.yaml spec.
- **`CLAUDE.md`** — rules 7 (codegen), 9 (K8s-native), 10 (operator is authoritative).
- **`Makefile`** — canonical source of build, test, lint commands.
- **`.golangci.yml`** — linter rule set (no nolint directives without cause; fix the code).
- **`.editorconfig`** — indentation: tabs in Go, 2 spaces in YAML; LF line endings.
- **`go.mod` / `go.sum`** — dependency lock files.
- **CRD YAML:** `operator/config/crd/gameplane.local_*.yaml` (generated from types).
- **RBAC YAML:** `operator/config/rbac/*.yaml` (`role.yaml` generated; the rest hand-maintained).
- **Helm integration:** `charts/gameplane/crd-manifests/` and `charts/gameplane/templates/crd-apply-hook.yaml` (pre-install/pre-upgrade CRD apply, then the chart's ModuleSources); `charts/gameplane/charts/gameplane-crds/crds/` is the separately published CRD chart.
