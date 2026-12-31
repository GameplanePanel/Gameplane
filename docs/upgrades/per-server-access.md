# Upgrade to per-server access

This breaking 0.x cutover retires GameServer collaborator annotations and supplemental cluster and namespace role bindings across the installation. A registration can be offline throughout the window. Its old grants still expire. Ownership, the account's primary panel role, manual role overrides and their logical primary binding survive. The built-in primary panel administrator gains coverage across current and future registrations. A retained write can become unusable when its corresponding view is missing. Review template authors separately. Creating templates and changing workload configuration now require the additional whole-cluster `templates:admin` permission. Existing `templates:write` grants do not include it.

## Releases older than v0.2.0-beta.7

Upgrade to v0.6.5 first, sign in once, then follow this guide from there. <!-- doc-versions: historical -->
Databases from v0.2.0-beta.3 to v0.2.0-beta.5 have no cluster on their role bindings and no hashed audit events. <!-- doc-versions: historical -->
The access reset needs both and refuses the administrator's correct password with `valid local primary administrator credential required`.
v0.6.5 adds them when it starts, with a normal `helm upgrade`. Sign in there so that the audit log has a hashed event. Servers, volumes and accounts stay. <!-- doc-versions: historical -->

## Before the window

**Keep the old API serving until the maintenance window.** The new API refuses to start on an installation that still needs activation. A live Helm upgrade from a pre-cutover release requires `--set api.accessMaintenance=true`.

Argo CD, `helm template` (with or without `--is-upgrade`) and client-side dry runs cannot inspect the installed Deployment. With the API enabled, they require an explicit choice. Set `api.accessMaintenance=true` for this cutover. For an already activated database, supply the `policy` digest from a successful `access-reset checkpoint` in `api.accessResetCheckpoint`. Use `api.accessResetCheckpoint=fresh` only for a verified empty database. Keep that option out of shared values files used for existing installations.

Stage the reset-aware API and operator with the UID-aware SFTP daemon. Record each image digest with the upgrade checkpoint. Use a release that includes [SFTP #11](https://github.com/GameplanePanel/sftp/pull/11) for the [listing cache](../sftp.md#listing-cache), UID-pinned operations and authenticated file edits. Upgrade the file agents and remote gateways together with the daemon. A scoped edit requires the new routes even if older daemons can still list files.

Before the dry run, verify each [remote workload identity](../gateway-install.md#remote-workload-identity). The registered credential needs named `get` access to every managed Namespace, including for primary administrators. Grant `get` on Services in each managed namespace to verify public LoadBalancer addresses. An unavailable namespace identity prevents safe assignment and can hide workloads from the panel.

Update game agents, capture sidecars and remote gateways before reopening the panel. Roll out the new images to existing game pods. Apply the [gateway network policy](../gateway-install.md#private-networking) on remote clusters. If you use DNS, upgrade the [DNS managers](../dns.md) too. Verify these capabilities on each connected cluster and repeat the checks before bringing an offline registration back into use.

- Live-only log and console readers need the dedicated `/logs/live` stream. A reader without history starts at the end and cannot replay old output after rotation. Verify that Logs and Console clear replayed setup output when a Block removes setup access. A reader who retains `logs.history` can still page through game output.
- Named RCON actions require `POST /scoped/actions/run` through the agent and any remote gateway. Check that the game pod has loaded the current command and parameter definitions. The API does not retry a mismatch on the legacy route.
- Check [installed game actions](../module-authoring.md#actions) as a primary panel admin, a non-admin with `server.view`, `console.send` and `logs.live`, and a player with one delegated action. Verify that the first two can run valid shortcuts on an interactive console, the player sees only the granted button and a Block on that action stops all three. Check the [exceptions](../module-authoring.md#quick-action-exceptions) for games without an interactive console.
- Verify a [game status readout](../../api/specs.md#game-status-and-player-lists-spec-039) on each cluster. The agent and gateway need `GET /scoped/status/v1` on the UID-bound route. A missing route or a different metric definition makes the readout unavailable. Check the effective template and roll out the matching game pod before retrying. The operator adds the missing template origin to servers created before 0.7.0, which their quick actions and metrics need. It does not restart them. A server that still runs an older template revision gets it with its next template update. The dashboard and MCP keep using `GET /servers/{name}/status`. The panel never falls back to the agent’s unfiltered `/status` route.
- Review [status commands](../module-authoring.md#status) before enabling monitoring. Move writes to named actions and remove raw roster and settings queries. For a count readout, check both the specific metric and `players.count` in the effective access preview. Review any changed permission meaning before approving it again.
- Verify that Kick and Ban use an uncached roster from `/scoped/players` on the **Players** tab and when delegated individually. Full console shortcuts use the game's native target. Check the current player ID or connection number before acting.
- [Content listing, installation, upload and removal](../../agent/specs.md#scoped-mod-installs) require the agent's `/scoped/content/v1/mods` routes. The API and gateway do not retry against legacy paths.
- Open an authorized file on a stopped server. Its file-only agent and any remote gateway must support `GET /scoped/files/ready` on the UID-bound route. If the file service keeps starting, [check the deployed agent and gateway versions](../sftp.md#troubleshooting).
- Local packet capture download and cleanup require a sidecar that verifies the capture UID in `/v1/targets/{serverUID}/captures/{name}/uids/{uid}/file`. Review any `fileCleanupUnconfirmed` result before retiring storage.

New, cloned and CSI-restored servers start with capture off. Enable it on the target through its dedicated controls. Change a generated `<name>-auto` backup schedule in **Server Settings**. Direct edits and deletion through the schedules API are refused.

The earlier `v0.7.0-beta.1` tag contains CS2 1.1.0. CS2 1.2.0 updates the game image. v0.7.0 publishes CS2 1.3.1. Review its proposed Match referee role and the match permissions for Administrator and Power User. [CS2 declarations in module #90](https://github.com/GameplanePanel/module/pull/90)

### Check clients and permissions

- Inventory [named game actions](../module-authoring.md#actions) used by people and automation. In **Users → Server Role Library → Game Template Roles**, review the module's declarations and any eligible additional buttons separately. Approving the declarations skips the suggestions. The bundled review covers only the matching verified Team Fortress 2 broadcast.
- Publish each additional permission you need, then assign it through a custom role or server membership with `server.view` and the required views and effects. Reapprove changed definitions even after a rollback. Expect acknowledgements or the documented save and count replies for delegated actions. Treat full console output as private. It can include raw RCON identifiers or unrelated terminal lines.
- On earlier beta builds the saved review may lack the prerequisites for a command or metric. Existing assignments keep their execution checks. For a direct membership change, the panel can read the verified server definition. Before delegating a role across a cluster or namespace, have a primary panel administrator select **Reapprove permission** for that entry in **Game Template Roles**. Review affected people and confirm the change, even if the definition matches. Retry the role preview. The delegate still needs the command or metric and its prerequisites throughout the scope.
- Review public links with their creators. A suspended owner or a Block on `server.view` stops a link from working. Restoring access can make it usable again unless it expired or was revoked. Issue a fresh link if a legacy row cannot establish the original server.
- Keep the returned server UID with its cluster, namespace and name. When provisioning returns `201` or cloning returns `200` with no body, the write succeeded but the panel could not verify a readable result. Refresh the server list. Retrying the write or opening a saved name can select a different server.
- An occupied load-balancer address still appears as `AddressInUse`. Open server details to follow the holder link if you can view both servers. Inventory, events and write responses omit that identity. A Kubernetes administrator can inspect the original GameServer condition or Service events for the address manager’s full diagnostic.
- Replace automation that sets collaborator annotations or calls the retired collaborator route. Use the membership preview and confirm the assignment against the current server UID. Compare [field permissions](../../specs/039-per-server-access/contracts/permission-catalog.md#settings-and-module-selectors) with the settings each person needs.
- For [account and server invitations](../standalone-panel.md#account-and-server-invitations), choose a panel role explicitly. The single-server form creates an account only when **Create account with Assigned servers only** is checked. Enable local sign-in and set `api.invitations.publicURL` for a setup link. Configure `api.invitations.smtpSecretName` for email delivery.
- Check the [target repository](../disaster-recovery.md#restore-one-server) before using a panel Restic restore. A recovery point now requires a writable, approved destination on the target when `backups.preRestoreRecoveryPoint.enabled` is true. For installations using named Secret reads, include the destination in `nativeRBAC.backupDestinationNames` and select it in the target's backup policy.
- Before cloning or restoring a server with mods, move legacy environment overrides to the server's mod list or pack selection. Check the selected provider, version and destination permissions. A new server starts with its own content request and no pending backup request from its source.
- Update [tunnel clients](../tunnels.md#save-the-provider-and-credentials) to save the provider before supplying its credential. Disable the tunnel and explicitly remove the credential before changing provider or frp relay. Check the current server UID, revision and action status after each save.
- Use a dedicated, correctly labeled Secret for each [OIDC provider](../oidc.md#adding-a-provider) and [notification sink](../notifications.md#sink-credentials-secrets). Rotate GitOps credentials at their source. The panel will not adopt an external Secret at a conventional name. To change an OIDC issuer or client, add a provider with a new name and Secret reference. Verify sign-in before retiring the old provider.
- Review module pull credentials as a primary administrator before linking them to a new source or recipient. For [bundle replacements](../module-authoring.md#uploaded-bundles), verify that the publisher also has `modules:upgrade`, `modules:catalog:read` and `modules:installed:read` in the cluster.
- Review each [external RCON grant](../module-authoring.md#authorize-an-external-rcon-secret) against the live GameServer UID and exact key. Check for shared owners, service labels or reused credentials before rollout. A controller will refuse a conflicting generated Secret. Preserve the existing object while identifying its consumers and move each use to its own credential.
- Check that each managed child has a single controller reference to its current parent UID. A same-named replacement cannot adopt old resources. Investigate conflicting owners before retrying. To [re-attach retained data](../operator-operations.md#re-attach-retained-data), verify the ownerless primary claim and use the documented annotation. Keep the original claim until you have verified the restored server.
- Check clients that call `/servers`, `/users/me/servers`, `/backups`, `/schedules` or `/restores`. A server-only account gets the same empty list for hidden and missing registrations, including through MCP. Keep the selected cluster together with the visible server’s namespace, name and UID. A list’s metadata cannot establish visibility. For `/namespaces`, browser clients get `{"namespaces":[]}` on both hidden and missing registrations. MCP still refuses both requests.
- For [template changes](../../operator/specs.md#template-revision-admission), clear protected inputs before changing their environment target or provider. Re-enter fresh credentials on the new revision. A module update cannot turn a stored password into an ordinary field.
- Inventory outstanding CSI restores and live input references before the window. When a plan references a replaced Secret, ConfigMap or server, review the current sources and submit a fresh restore. Do not edit a controller's copy plan or identity annotations to force a retry.
- Use `audit:scope:read` for [cluster or namespace audit reviews](../install.md#audit-log). Panel CSV exports mark possible spreadsheet formulas with `[text] `. Request JSON if your client needs the original values.

### Bundled PostgreSQL

Keep the release on its existing database throughout maintenance and recovery.
Check the running API Deployment's `GAMEPLANE_DB_DRIVER` and
`GAMEPLANE_DB_DSN` source before changing the chart. A bundled installation
uses `api.db.driver=postgres` with no external DSN or existing Secret.
CloudNativePG manages the `gameplane-db` Cluster. Preserve its existing
PostgreSQL major version, instance count and storage settings. Keep an external
PostgreSQL installation's connection values in **both** Helm upgrades. Dropping
them selects the bundled database. Keep SQLite on `api.db.driver=sqlite`.

If the bundled backup volume is lost, follow the [panel recovery procedure](../panel-recovery.md#restore)
with the API still fenced. The temporary `gameplane-db-bind-backups` Job
prepares the replacement volume. Keep the original dump or snapshot and
its checkpoint until you have verified the restored installation.

For every reset command on the bundled database, run a private maintenance
Pod in the release namespace. Use the new API binary and PostgreSQL client
tools compatible with the installed major version. A combined panel uses the
`gameplane-api` service account for the inventory and drain check. For a
standalone panel, disable Kubernetes token mounting, mount its original
management key read-only and pass `--standalone`, `--panel-key-file` and any
configured `--remote-allowed-cidrs` on every command. Keep the operator and
database replicas running.

Use the backup Pod label allowed by the chart's database NetworkPolicy.
The `gameplane-api` Pod label selects serving endpoints and would prevent
the drain check from succeeding. Copy the following settings into the
maintenance Pod along with the namespace and credential settings below.
Project only the CA certificate, leaving the private key in its Secret.

```yaml
metadata:
  labels:
    app.kubernetes.io/name: gameplane-db-backup
spec:
  containers:
    - name: maintenance
      env:
        - { name: GAMEPLANE_DB_DRIVER, value: postgres }
        - name: GAMEPLANE_DB_DSN
          valueFrom:
            secretKeyRef: { name: gameplane-db-app, key: uri }
        - { name: PGSSLMODE, value: verify-full }
        - { name: PGSSLROOTCERT, value: /etc/gameplane/db-ca/ca.crt }
      volumeMounts:
        - { name: db-ca, mountPath: /etc/gameplane/db-ca, readOnly: true }
  volumes:
    - name: db-ca
      secret:
        secretName: gameplane-db-ca
        items: [{ key: ca.crt, path: ca.crt }]
```

At the SQL backup step below, take a [manual bundled backup](../panel-recovery.md#what-is-backed-up-and-where)
**after** draining API replicas and writers. Record the exact `gameplane-*.dump`
filename from the completed Job. Copy that file from `gameplane-db-backups`
to private maintenance storage as `panel.backup` and retain an independent
copy. For a ReadWriteOnce claim, release the backup Job's mount before
attaching it read-only to a transfer Pod. Ensure no scheduled backup, restore,
pool or external client is connected to the panel database during activation.
If you pause the backup schedule, record its previous state and restore it
after verification. A nightly dump from before the fence can omit recent
decisions. Verify the archive, its SHA-256 and the audit head as below.
Keep the full checkpoint outside the backup volume and take a new matching
dump and checkpoint after activation.

### Prepare the inventory


1. Notify users when dashboard, REST, MCP, Files and SFTP access will stop. Running games can stay online. Notify automation owners that manual invites require an explicit primary role. Choose **Assigned servers only** for an account whose workload access comes entirely from assignments. Send its API role ID `@assigned-servers-only`.
2. Run the **new** API binary in a private maintenance job. Authenticate with a current browser session for a built-in primary administrator or the local recovery credential described below. The session examples use a temporary mode-0600 file mounted at `/run/secrets/panel-session`. Keep credentials out of command arguments, logs and shell history.
3. Reproduce the deployed API's settings for **every** reset command. A separate Pod does not inherit the Deployment's environment or arguments. The examples assume these settings are already in place.

   - Set `GAMEPLANE_NAMESPACE` to the release namespace, or pass `--namespace`. Copy the `GAMEPLANE_DB_DRIVER` and `GAMEPLANE_DB_DSN` sources, including TLS settings for PostgreSQL. On SQLite, mount the original database volume at the same path. If it cannot be mounted safely while the old API is running, wait for the drain.
   - For a combined installation, use the API's `GAMEPLANE_CREDENTIALS_NAMESPACE` and `GAMEPLANE_EXTRA_NAMESPACES` values. With `nativeRBAC.remoteClusters=false`, append `--remote-clusters=false` to each command to inventory local namespaces without listing registrations.
   - For a standalone panel, mount the original management key read-only. Set `GAMEPLANE_STANDALONE=true`, `GAMEPLANE_PANEL_KEY_FILE` to the mounted file and `GAMEPLANE_REMOTE_ALLOWED_CIDRS` to the API's configured comma-separated list. Leave remote registration inventory enabled.

4. Mount a private, writable `TMPDIR` with space for a full copy of the backup. For PostgreSQL, run the new API binary in a maintenance environment with a compatible [pg_restore](https://www.postgresql.org/docs/17/app-pgrestore.html) on `PATH`. The distroless API image does not include PostgreSQL client tools. Verify that the database contains a hashed audit event and retain its ID and hash independently.

   A dry run can inspect an empty audit table. Activation on either database requires a positive event ID and its 64-character SHA-256 hash. For an installation created before audit chaining, check the newest event and the `audit.head` entry in `config`. If only older unhashed events remain, or the log is new or fully pruned, first verify the existing audit chain on the trusted installation. Before fencing, sign in through the chain-aware panel with a local account or perform another audited action. Confirm that the latest event matches `lastID` and `hash` in `audit.head`. If evidence disagrees, investigate before proceeding. Never edit audit rows to supply missing evidence.

5. An early inventory is optional and advisory. The `gameplane-api` service account shipped in v0.6.2 to v0.6.5 lacks named `get` on Namespaces. The new CLI needs it on `kube-system` for the local cluster identity and on each managed game namespace for its UID. Missing reads can produce `unknown: true` with no listed servers even on a healthy cluster. Check the live permissions and treat those scopes as unverified. The maintenance chart supplies the local reads before the authoritative inventory. Keep reports private.

```sh
umask 077
/api access-reset dry-run < /run/secrets/panel-session > preflight.json
```

**Verify recovery after session expiry before taking the cutover backup.** The backup must contain an enabled local login provider, a working password for a built-in primary administrator, and that account's `local/*` primary binding. For an OIDC-only installation, use the **currently deployed release** to prepare a local recovery account before the fence. Its `bootstrap-admin` command supports `--enable-local-login`, `--username` and `--password-stdin`. Record the credential in the operator's protected recovery store. On an existing pre-reset database, the upgraded bootstrap command is fenced until activation. [Local administrator recovery](../security.md#lockout-guard-and-break-glass)

For a Helm installation, this example runs the **deployed** command on the trusted installation. Set `ns` to the release namespace and choose an unused recovery name. Back up the sign-in settings first. In v0.6.2 to v0.6.5, enabling local login commits separately from creating the administrator. If creation fails, inspect the provider state before retrying.

```sh
kubectl -n "${ns:?set the release namespace}" exec -i deploy/gameplane-api -- \
  /api bootstrap-admin --enable-local-login --username recovery-admin --password-stdin \
  < /run/secrets/recovery-admin-password
```

Prove the credential with the **new** binary before taking the cutover backup. This dry run reads the same database without creating a browser session. If the database volume requires exclusive access, run it once the old API has stopped. A successful credential check alone does not verify the inventory.

```sh
umask 077
/api access-reset dry-run --local-admin recovery-admin \
  < /run/secrets/recovery-admin-password > recovery-preflight.json
```

Check every `primaryAdminExpansion` entry. If `hasPrimaryBinding` is false on an admin, activation will grant a previously unbound account administration across all workloads. Leave that ID out of `confirmPrimary` and keep the fence closed until the intended role is verified. Resolve accounts whose reported `hasPrimaryBinding` is false against the authoritative primary assignment and administrative records. An OIDC account with a manual override keeps the stored override. OIDC sign-ins using group-controlled assignments continue to synchronize the primary role. If group changes demote the last primary administrator, recover a dedicated local account with `/api bootstrap-admin --enable-local-login --username recovery-admin --force --password-stdin` using a protected password on stdin. Run the deployed version before migration or the upgraded version after activation. Correct the group mapping before relying on SSO again.

Choose a recovery username that has no pending invitation. Even with `--force`, the upgraded command refuses pending names. The upgraded command rolls back the local sign-in change and the administrator update together on failure.

Read each supplemental assignment's `priorPermissions` alongside the primary role's `retainedPrimaryPermissions` and `missingViews`. The collaborator entries list `priorRouteKeys` for the old single-server fallback. Those keys covered reads, console access and supported subresource writes on that server. They never conferred a namespace role, full-object updates or owner-only operations. A missing namespace UID on an offline registration means its identity still needs verification.

## Fence and activate

1. Close ingress to all panel replicas and gateways. Drain live WebSockets, MCP, Files and SFTP transfers. Pause GitOps, self-healing, bootstrap jobs, sign-ins and out-of-band writers that could change authorization or ownership. For Helm, scale the published `gameplane-api` Deployment to zero. Stop every other API replica and wait for all API Pods and bootstrap jobs to exit. Isolate old database credentials and routes so an old binary cannot return after activation. Retain this fence until verification is complete.
2. **Before changing CRDs or upgrading the release**, retain a verified SQL rollback backup, the release settings and any original standalone management key. Protect the key separately. Export GameServers with their annotations and UIDs, registration and namespace identities, immutable template and permission-history ConfigMaps, and module provenance records. Keep the matching workload backup and record offline inventories. Keep those scopes fenced until their metadata can be verified.
3. For a Kubernetes installation, install the maintenance revision with the new images, preserving the existing database, storage, namespaces and usual `api.replicas` setting. Keep any [bundled PostgreSQL](#bundled-postgresql) database on its running major version. Defer database moves and key rotation to a separate verified window.

   - For Helm, include the release's values and `--set api.accessMaintenance=true --set-string api.accessResetCheckpoint=`. The [CRD hook](../install.md#helm-crd-caveat) applies the matching definitions before the native operator upgrade. If you disabled the hook, apply those CRDs first and wait for them to be Established. A standalone panel skips the local CRD hook. Upgrade each workload cluster's CRDs before its operator.
   - For [Argo CD](../argocd.md#upgrades-and-rollback), manually sync the matching CRDs first, then the workload with `api.accessMaintenance` set to `true` and `api.accessResetCheckpoint` set to `""`. Keep automated sync and self-healing paused.

4. On Kubernetes, check the live `gameplane-api` Deployment for `gameplane.local/access-reset-protocol: pending`, desired replicas zero and an observed generation matching the new revision. Wait for all reported replicas, including terminating ones, to reach zero. Confirm no Pods matching `app.kubernetes.io/name=gameplane-api` and no active bootstrap jobs remain. Check that the maintenance identity can read the required Namespaces. A standalone panel uses its stored remote registrations. On Compose or a host, verify directly that every API container or process has stopped.
5. Take the cutover SQL backup under this fence and retain the matching workload snapshot. Use SQLite's online backup facility or `VACUUM INTO` on a quiescent installation. For PostgreSQL, use `pg_dump -Fc` with its default text COPY data for the panel schema. A PITR recovery point also needs a matching verification dump. Record the SHA-256 and independent audit head. Test restoration in an isolated destination and close other client connections to the panel database, including backup jobs and connection pools, before activation.
6. Run the **authoritative** inventory with the maintenance settings. Review `primaryAdminExpansion`, registration and namespace UIDs, known-empty scopes, unavailable scopes, owners, both retired sources and the expected independent access. Investigate any unexpected unknown scopes. Verify the last audit event ID and hash against the independent record.

```sh
umask 077
/api access-reset dry-run < /run/secrets/panel-session > fenced.json
```

Create a private `fence.json` using the digest from `fenced.json`. Discard any earlier preflight digest. Each input must be one UTF-8 JSON object of at most 1 MiB. Use each field once, including in the recovery checkpoint.

```json
{
  "window": "change-ticket-or-maintenance-window-id",
  "oldReadersDrained": true,
  "writersIsolated": true,
  "digest": "<digest from fenced.json>",
  "backupSha256": "<SHA-256 of the verified backup>",
  "auditId": 1234,
  "auditHash": "<independently retained event hash>",
  "confirmPrimary": []
}
```

The drain and isolation fields cover external processes and writers. Verify them against your process inventory and database access controls. Activation also checks that the native API Deployment has reached zero replicas and no API pods remain. It requires an exclusive SQLite lock or a drained PostgreSQL database and locks the legacy access tables through commit. Keep the external fence in place to prevent reconnects. Add an account ID to `confirmPrimary` only after checking which primary role belongs to it. Activation recreates only that logical binding from the current authoritative primary role. Every supplemental row goes through the reset.

Keep the API at zero and every writer fenced while activating and collecting the checkpoint.

```sh
set -eu
umask 077
/api access-reset activate --fence-file fence.json --backup-file panel.backup \
  < /run/secrets/panel-session
/api access-reset checkpoint < /run/secrets/panel-session > activated.json
```

The command checks the SHA-256 of a private backup copy before opening the database for writes. SQLite checks the copy read-only for integrity. PostgreSQL reads the custom archive without executing its SQL. Both compare the audit anchors, accounts, authentication settings, durable credentials, OIDC identities, roles, permissions and bindings against the fenced installation. For standalone installations the encrypted Secrets, registration records and key identities must match the stopped database exactly. Take the dump after stopping health probes. A matching audit head alone is insufficient. The latest migration must match the pre-cutover schema, and the highest audit ID and its hash must match the fence.

A share issued before servers had UIDs depends on the link creation time. A chart-managed SFTP token can re-enroll only if its original seed flag survives. A display name can also be the default SFTP login. The backup and fence cover all three. When switching binaries before activation, rerun the dry run and rebuild the fence from the trusted installation and matching backup. Keep the original fence for retries of an activation that already committed.

The command refreshes the registration and server inventory after backup inspection, reruns the live report and commits schema migrations, the review queue, the reset boundary and the audit event in one transaction. After an interruption, restart the same command with the original fenced inputs, including the audit position and primary binding confirmations. An inactive upgraded database still requires a matching backup. A successful retry for the same boundary returns `active: true` and `activated: false`. It preserves decisions made since activation.

Some earlier beta builds could leave an inactive schema after an interruption. Activation accepts the initial four base roles and the migrated primary and legacy bindings. It refuses unexpected decisions such as a direct membership, a changed base role, a pending invitation or an SFTP token already bound to a registration. PostgreSQL also locks these tables during activation. If the check fails, keep traffic fenced, preserve the database and compare it with the independent backup and decision history. Restore a verified pre-cutover backup if necessary. Do not clear rows or reset role definitions to make the check pass. The check runs only before first activation. Retrying the same committed boundary preserves later grants and role edits.

## Verify and reopen

Store `activated.json` independently and take a new, matching SQL and workload backup while the API is still stopped. Keep the pre-cutover backup separate. Verify the activated installation against the retained checkpoint before reopening.

```sh
set -eu
/api access-reset verify-recovery --checkpoint-file activated.json \
  < /run/secrets/panel-session > /dev/null
policy=$(jq -er '.policy | select(test("^[0-9a-f]{64}$"))' activated.json)
```

Reopen the Deployment using the same release values with `--set api.accessMaintenance=false --set-string "api.accessResetCheckpoint=${policy:?verify the checkpoint first}"` or the equivalent values in Argo CD. Only the 64-character policy digest belongs in the chart. Keep the full checkpoint private. This value records operator acknowledgment. The chart checks its format and the API independently checks the active database boundary at startup. Keep the digest in offline render settings for later syncs. Subsequent live Helm upgrades can use the running Deployment's protocol marker.

Start reset-aware replicas behind the fence. Check [fleet list completeness](../scalability.md#per-server-access) at the expected load. Review any `partial: true` response before relying on the list. Check the primary administrator, an owner, a collaborator-only account and a supplemental-only provisioner against the fenced report. Check the original and a same-named replacement server by UID. An authorized call to `PUT /servers/{name}:collaborators` returns HTTP 410 with a successor link. Hidden targets retain their hidden response. Move clients to `/servers/{name}/access/members` and obtain a current preview before writing.

Review the outstanding assignments in the dashboard or through `GET /access/review`. A primary admin can select **Keep access removed**, choose an explicit direct role or custom grant on the verified UID, or assign an infrastructure role with optional inherited server roles on a verified scope. The direct and scope editors accept `reviewId` when replacing a matching pending assignment. Use a separate preview for a replacement UID. Keep offline or uncertain inventories open for investigation. There is no default replacement grant. Deleting a person closes their pending items as `account-deleted` and preserves both the evidence and prior decisions. A later account with the same username receives no rights from those records.

For a replaced server, an existing Block can still hold a matching restriction for review. Check the original and new UIDs before removing or rebinding that Block. To review a template change, open **Users → Server Role Library → Game Template Roles**, then choose the cluster and game. Select **Use a running server’s template revision** when the deployed workload still uses another revision. Review the affected people and all matching installations. Select a replaced server again before confirming.

When automating a scope-role or binding change, confirm with the same account and the token from that preview within 15 minutes. A verified new server can join under the reviewed inheritance rule. A changed namespace or server identity, a change in the reviewed rights, or an expired token requires a fresh preview. Treat an unknown inventory count as unresolved. The role library reports stored direct assignments separately from the current workloads it could verify.

**Check the [local SFTP Secret](../sftp.md#local-service-token) before the first restart.** An older API could discard a revocation after 30 days. The upgrade cannot recover a discarded record. Rotate any local token whose status you cannot verify and prevent rollback to older Secrets. For a Secret managed outside Helm, set `serviceTokenSecret` of the `gameplane-sftp` add-on to its name, or `useExistingLocalServiceToken=true` to keep the default name. Verify a scoped login after the rollout.

**Re-enroll each remote SFTP endpoint before reopening.** Only the local chart-seeded token is rebound automatically. Existing remote tokens and endpoint records lack a registration UID. Upgrading the daemon alone leaves those credentials unusable.

1. Verify the current registration UID. In **Clusters**, open that cluster's SFTP drawer and select **Create service token**. Keep the one-time value private.
2. Replace the `token` key in the Secret that `serviceTokenSecret` of the remote cluster's `gameplane-sftp` add-on names. Roll out the UID-aware daemon with the updated Secret and verify its HTTPS connection to the central API.
3. Save the endpoint address and independently verified SSH host key fingerprint again. Verify an SFTP login and the expected server list using a scoped account, then retire superseded credentials. Keep offline endpoints closed until they pass these checks. [Remote SFTP setup](../sftp.md#remote-clusters)

Open ingress only after verifying the deployment is using the reset-aware API, authorization projections and UID-aware SFTP daemon. Retain an independently protected decision checkpoint and audit trail with each policy backup. Refresh the independent evidence after later assignments, revocations, ownership transfers, Blocks, role edits and template decisions.

Update archive automation to stage uploads and confirm the reviewed Restore separately. Confirmation sends the Restore UID and generation. Operators can delegate staging and overwrite to different accounts. [Archive procedure](../operator-operations.md#backup-archives-download-and-upload)

Panel role changes that alter credential issuance require a matching issuance preview. Removing an issuance permission stops future issuance. A previously issued node bootstrap token expires after 24 hours unless revoked earlier. The read kubeconfig requests a one-hour client certificate and the cluster controls its actual expiry and access. Revoke outstanding SFTP service tokens separately on their registration.

## Reviewing a returning cluster

In **Users → Review assignments**, expand the outstanding inventory for the cluster and select **Inspect returning inventory**. Compare the registration and namespace UIDs from activation with the observed UIDs. A changed registration or namespace stays in the queue for an explicit decision. A partial list shows how many servers the panel could inspect. An empty complete list describes the present inventory only.

The preview lists previously unrecorded collaborator annotations on the observed server UIDs. Each entry identifies whether the former namespace or server UID was unknown, the server was replaced, or the former relationship could not be verified. Select **Record observations for review** to retain those findings. This writes review evidence only. The original marker stays pending until a primary administrator selects **Keep access removed**. Repeating the inspection skips recorded or decided observations.

The API accepts `POST /access/review/{inventoryItemId}/returning/preview` with `{}`. Confirm using `PUT /access/review/{inventoryItemId}/returning` with the returned `preview` token. Confirmation checks the live inventory again. If it changed, inspect it again before saving. For a replacement, unknown former UID, or newly observed relationship, use the ordinary access editor and preview a fresh grant on the current identity.

## Refresh the recovery checkpoint

Recovery requires a **version 2 checkpoint** made with the current binary. The current binary rejects earlier fingerprints that omit standalone credentials, including older files marked version 2. Checking the version alone cannot establish a match. Before relying on a backup, run the current binary against the trusted, activated installation with writers fenced, take a matching SQL and workload backup, and verify the checkpoint while the installation is still trusted.

```sh
umask 077
/api access-reset checkpoint < /run/secrets/panel-session > checkpoint-v2.json
jq -e '.version == 2' checkpoint-v2.json
/api access-reset verify-recovery --checkpoint-file checkpoint-v2.json < /run/secrets/panel-session
```

If retention removed every audit event, the latest ID and hash must still agree in `audit.checkpoint` and `audit.head`. A version 2 checkpoint made after full pruning by an older beta may show `auditId: 0` and an empty `auditHash`. Refresh it using the commands above on the trusted installation **before recovery**. An installation with no events and neither audit record keeps the empty position.

Activation and recovery verify the retained audit chain within the same transaction as the policy check. Recovery also compares the event IDs and scope assignments used by server activity and scoped audit views. If retention removes scoped events, take a new matching backup and checkpoint from the trusted installation. An unexpected change to a retained event, its assigned scope or the pruning boundary warrants investigation before reopening.

Retain that file and the audit head independently of the backup. Refresh both after issuing or revoking credentials, renewing invitations, resetting passwords, changing sign-in providers or modifying access. Also refresh them after a display name or SFTP login change. The fingerprint covers password hashes, session epochs, OIDC links, sign-in settings, provider and mod registry credential histories, MCP and SFTP credentials, endpoint identities and share links with their creation times. It includes both the pending account and invitation email addresses, token digest, expiry, issuer, role and reviewed server identities. The checkpoint omits the credential values, short-lived sessions and usage timestamps. Expired browser sessions do not invalidate the checkpoint.

On a standalone panel, take a new checkpoint and matching backup after [rotating the management key](../standalone-panel.md#rotate-the-master-encryption-key), changing a stored Secret, replacing a kubeconfig or updating a gateway. Retain the corresponding key separately. Verification covers the encrypted Secret records, current and previous key IDs, registration identities, kubeconfig references, gateway URLs and TLS Secret references. Health probes that update only registration status and resource version do not change this fingerprint. For a Kubernetes-hosted panel, back up the external Secrets and registrations separately and verify their identities and revocations before opening ingress.

If the trusted installation is unavailable and you have only an older checkpoint, keep traffic fenced. Recover a matching independently verified backup or reconcile the missing decisions and credential revocations against trusted external evidence before establishing a new recovery point. Generating a checkpoint from an unverified restore cannot prove that revocations survived.

## Restore under a fence

**Never start a pre-cutover binary on the upgraded database, even with `--allow-newer-schema`.** Older APIs ignore `binding_kind` and can authorize workload rows as supplemental grants. They also ignore `users.suspended`, which can let suspended accounts sign in. Keep ingress and writers fenced. Recover with a compatible binary and a verified checkpoint. If reverting the entire release is unavoidable, isolate a matched pre-cutover database and workload backup and reconcile access changes made since that backup before reopening.


Restore the SQL backup and corresponding workload authorization metadata with all readers, sign-ins and writers fenced. For a pre-reset backup, repeat the fenced dry run and activation before starting an API. For a post-reset backup, verify the boundary, policy fingerprint, workload identities and audit position against independently retained evidence.

Include the GameServer annotations, server-owned immutable template and permission-history ConfigMaps, and operator-managed module provenance records in the workload backup. The checkpoint covers each observed server’s history reference, the SQL approval and reapproval records, exact role selections, and the subject, target and disposition of each reset review. A restored server needs its history pages to verify previously changed controls. After an offline rollout or rollback, review each suspended permission before granting it again.

Malformed sign-in settings prevent local authentication. [Bootstrap recovery](../security.md#lockout-guard-and-break-glass) explains the explicit archive option on an activated installation. Do not replace sign-in settings or bootstrap an account on an unverified restore to make it pass. A recovery change on the trusted installation requires a new backup and checkpoint.

If the backup's session has expired, use the existing password of a built-in primary administrator with local login enabled in that backup. All four reset commands accept `--local-admin USERNAME` and read the password from standard input. The command verifies the stored account, logical primary binding, provider and password inside the recovered database without creating a session. The following example reads a private recovery secret.

```sh
/api access-reset verify-recovery --local-admin recovery-admin \
  --checkpoint-file independently-retained.json < /run/secrets/recovery-admin-password
```

With an unexpired primary session, read the session from the protected file.

```sh
/api access-reset verify-recovery --checkpoint-file independently-retained.json \
  < /run/secrets/panel-session
```

A mismatch keeps the recovery unverified. Restore later records or use PITR to the independently recorded decision point. Reconcile every intervening grant, removal, role change, ownership change, Block and template approval or withdrawal before reopening. Keep workloads with uncertain authorization isolated until the primary admin has reviewed the fresh decisions and the operator has recorded a new verified recovery point. Old annotations, installation names and an old copy of a role are insufficient evidence for restoring a permission.
