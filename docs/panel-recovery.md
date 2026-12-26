# Recovering the panel while games keep running

Panel SQL state, Kubernetes desired state and game files are separate recovery
domains. A game-volume backup cannot reconstruct panel users, password hashes,
roles/grants, sessions, share links, configuration, audit history or standalone
cluster registrations and encrypted credentials. Recover the failed domain;
restoring the panel does not require deleting or recreating live games.

This runbook extends [standalone storage and key recovery](standalone-panel.md#storage-and-recovery).
Standalone SQL storage was introduced in PR [#630](https://github.com/GameplanePanel/Gameplane/pull/630).
PR [#707](https://github.com/GameplanePanel/Gameplane/pull/707) added PostgreSQL-backed
E2E coverage; it does not provide PostgreSQL backup, PITR or failover automation.
The database the chart creates is the exception: it has a daily backup and one
restore procedure, in [Bundled database: backup and restore](#bundled-database-backup-and-restore).

## Backup inventory and targets

Record the deployment mode, software/schema version, database location and
backup completion time. Keep the following inventory outside the failed panel:

| Domain | Retain and verify |
| --- | --- |
| SQL, both modes | Consistent SQLite database/WAL snapshot or external PostgreSQL backups and WAL/PITR; users, role bindings, configuration, sessions/shares/API tokens and audit chain. Standalone also stores management objects and encrypted credentials here. |
| Kubernetes | Cluster/etcd recovery procedure, CRDs, GameServer/Module/ModuleSource/Backup/Restore resources, namespaces/RBAC, management/config/agent/registry Secrets, certificates and external provider credentials. Combined mode stores management resources and remote credentials here, rather than in standalone SQL. |
| Workload data | Primary, extra and mod PVCs, PV identities, storage classes/topology, retention policies, Restic repositories/passwords, CSI snapshot classes/content and backend access. Include game-specific save/restore consistency requirements. |
| Key custody | The exact standalone 32-byte management key, separately protected from database archives, plus keys needed by retained older backups after rotation. Preserve relevant certificate/private-key and secret-manager recovery procedures. |
| Authorization evidence | Keep the independent access checkpoint and audit exports, including account and owner IDs, scope and direct assignments, Blocks, role revisions, template decisions and subsequent credential revocations. Record registration, namespace and server UIDs. |

Set targets for each deployment before a drill. Fill in the maximum acceptable
age of restored management state (**RPO**), maximum time from loss until verified
service (**RTO**), responsible operator, backup schedule and restoration location.
Check measured results against those targets and adjust the backup schedule,
storage, tooling or staffing when they are missed. Chart defaults are not a
universal RPO/RTO promise. Measure game-data recovery separately.

For SQLite, stop every API process and use a SQLite backup tool or copy the
database **and its WAL state** consistently. Never copy only a live `.db` file.
Run `PRAGMA integrity_check` against the restored copy. The CI drill uses SQLite's
backup API with the panel stopped and converts the archive to DELETE journal mode
so it is self-contained. Keep the archive read-only and restore to a separate
working copy. Use the ownership/key permission rules in the standalone guide.

For PostgreSQL, assign backup/PITR/failover to the database platform: schedule and
test base backups plus WAL retention, protect credentials and select an explicit
recovery timestamp/LSN. Restore into an isolated instance, validate schema and
data, and prevent split-brain writes before switching the API's DSN. Stop all API
writers for offline credential invalidation and start one API process first
after recovery. An install with `api.postgresHA.enabled` returns to its
configured replica count once that process is verified. The SQLite CI drill does not certify a PostgreSQL service's PITR/RTO.

## Bundled database: backup and restore

This section is for the database the chart creates (`api.db.driver=postgres`
with no connection of its own, see [Database](install.md#database)). A
PostgreSQL server you run yourself is backed up by its own platform, as
described above.

### What is backed up, and where

Every day at 03:17 the CronJob `gameplane-db-backup` removes dumps older
than 7 days (`api.db.bundled.backup.keepDays`) from `gameplane-db-backups`,
always keeping the newest one. It writes a dump while the panel runs and
reads the file back to the end. A truncated file is removed and the job fails.
A fresh panel needs its first user before the nightly or manual backup can
write a dump. If an empty database has older backups on the volume or in S3,
the daily job fails until you restore one. This keeps the backup alert active.
Only the release Job `gameplane-db-first-backup` can report older S3 backups
and finish without writing a dump. Check its log and [restore](#restore)
before reopening the panel. The chart sets `FIRST=false` for the daily S3
step even if the S3 Secret contains a key named `FIRST`.

The volume is 2Gi by default (`api.db.bundled.backup.storage.size`). It holds
one file per day for `keepDays` days and one more for each restore, which
saves what the database held first. Give it at least ten times the size of
one backup, which the log of each backup lists. When it is full, the backup
fails with `If the volume is full` in its log and the newest good backup
stays; a restore then refuses to start, because it has no room for its own
copy. To get room, set a larger size where the storage class can grow a
volume, set fewer `keepDays`, or delete files by hand from a Pod that mounts
the volume, oldest first and never the newest `gameplane-*.dump`. Kubernetes
reports how full a volume is only while a Pod uses it, which these jobs do
for seconds a day, so there is no alert on free space: the alert on old
backups fires instead, 36 hours after the last good one.

**That volume is in the same cluster as the database. A lost cluster loses
these backups too.** To keep a copy elsewhere, name a Secret that describes a
[restic](https://restic.net) repository in S3-compatible storage; every backup
is then also sent there, and snapshots older than `keepDays` are removed.
The file on the volume is written and old files are removed before S3 is
contacted, so an S3 outage does not stop either. The job fails while S3 is
away, and each new try of that job sends the same file again instead of
writing another. Each try reads the file to its end first, and writes a new
backup when the file can no longer be read.

Create the Secret:

```sh
kubectl -n gameplane-system create secret generic gameplane-db-s3 \
  --from-literal=RESTIC_REPOSITORY=s3:https://s3.example.com/my-bucket/gameplane \
  --from-literal=RESTIC_PASSWORD='a long password of your own' \
  --from-literal=AWS_ACCESS_KEY_ID='the access key' \
  --from-literal=AWS_SECRET_ACCESS_KEY='the secret key'
```

Then turn the copy on, with the chart version you have installed.
`helm list -n gameplane-system` shows it at the end of the `CHART` column:

```sh
VERSION='your installed chart version'
helm upgrade gameplane oci://ghcr.io/gameplanepanel/charts/gameplane -n gameplane-system \
  --version "$VERSION" \
  --reuse-values --set api.db.bundled.backup.s3.existingSecret=gameplane-db-s3
```

Keep `RESTIC_PASSWORD` outside the cluster: without it the S3 copy cannot be
read. If the S3 server uses a private CA, add the CA to the same Secret
(`--from-file=ca.crt=...`) with `--from-literal=RESTIC_CACERT=/s3/ca.crt`; the
Secret is mounted at `/s3`. The backup does not hold the standalone encryption
key, which must be [kept apart](standalone-panel.md#storage-and-recovery).

Take a backup by hand at any time, for example before an upgrade:

```sh
kubectl -n gameplane-system delete job gameplane-db-backup-now --ignore-not-found
kubectl -n gameplane-system create job --from=cronjob/gameplane-db-backup gameplane-db-backup-now
kubectl -n gameplane-system wait --for=condition=complete job/gameplane-db-backup-now --timeout=15m
kubectl -n gameplane-system logs job/gameplane-db-backup-now --all-containers
```

The log ends with the list of the files on the volume. For a verified recovery
point, fence all writers and take a manual backup with a matching
[access checkpoint](upgrades/per-server-access.md#refresh-the-recovery-checkpoint).
Retain the dump name or S3 snapshot ID, its digest, the checkpoint, the audit
head and the workload inventory independently. Nightly dumps capture SQL
only. They cannot prove that a later access revocation survived a restore.

### Restore

The procedure is the same after a mistake, after the database was lost and
after the whole cluster was lost. Game servers keep running throughout.
Block external access, isolate old writers and pause automated rollouts first.
Keep that fence until the restored policy and all later changes are verified.
Run the shell blocks with `set -eu` and stop at any error. They use Helm,
`kubectl` and `jq` with the recovery cluster as the current context.

1. Restore CloudNativePG, the namespace and required Secrets if lost. A
   standalone panel needs its [encryption key](#missing-or-wrong-management-key)
   back first. Set `PANEL_CHART` to the verified chart directory and
   `PANEL_VALUES` to the protected values file for this release, including
   the original database major version, backup settings and normal number
   of API replicas. Confirm these match your installation before proceeding.
   Stop the old API before Helm can create a replacement database. Keep the
   release in maintenance even when the cluster is new.

   During a live Helm install or upgrade in maintenance, a missing or pending
   backup claim starts `gameplane-db-bind-backups`. This Job mounts the volume
   so a `WaitForFirstConsumer` storage class can provision it. It has no database
   or S3 credentials. A successful Job means the mount was accessible. You
   still need the original backup and its independent checkpoint. If the claim
   stays pending, check the Job, the claim events and the storage class before
   continuing. A bound volume needs no Job. Offline renders skip this step.

   <!-- e2e:bundled-db-restore-maintenance -->
   ```sh
   : "${PANEL_CHART:?set PANEL_CHART}" "${PANEL_VALUES:?set PANEL_VALUES}"
   deployment=$(kubectl -n gameplane-system get deployment gameplane-api --ignore-not-found -o name)
   if [ -n "$deployment" ]; then
     kubectl -n gameplane-system scale deployment/gameplane-api --replicas=0
   fi
   pods=$(kubectl -n gameplane-system get pods -l app.kubernetes.io/name=gameplane-api --field-selector='status.phase!=Succeeded,status.phase!=Failed' -o name)
   for pod in $pods; do
     kubectl -n gameplane-system wait --for=delete "$pod" --timeout=5m
   done
   pods=$(kubectl -n gameplane-system get pods -l app.kubernetes.io/name=gameplane-api --field-selector='status.phase!=Succeeded,status.phase!=Failed' -o name)
   test -z "$pods"
   helm upgrade --install gameplane "$PANEL_CHART" -n gameplane-system --values "$PANEL_VALUES" \
     --set api.accessMaintenance=true --set-string api.accessResetCheckpoint= --wait --timeout 10m
   deployment=$(kubectl -n gameplane-system get deployment gameplane-api -o json)
   printf '%s\n' "$deployment" | jq -e '.spec.replicas == 0 and .metadata.annotations["gameplane.local/access-reset-protocol"] == "pending"'
   ```
2. Select the backup that matches the retained evidence. For S3, use
   `restic snapshots --host gameplane-db --tag gameplane-db` to match the
   recorded dump path and set `SNAPSHOT` to its full snapshot ID (use
   `--json` to see all 64 characters).

   Set `BACKUP` in the shell that runs step 3. Use the full snapshot ID
   prefixed with `s3:`, for example `BACKUP="s3:$SNAPSHOT"`. For the volume,
   set `BACKUP` to the recorded filename, for example
   `BACKUP=gameplane-20270105T031700Z.dump`. An empty value or `s3:latest`
   could select a backup of a replacement database. The command rejects both.

   Keep the suspended CronJob under Helm's control. Editing its environment
   with `kubectl set env` can prevent the next Helm upgrade. The command
   builds a one-off Job from that template and sets the same selection on
   each step before submitting it. A retry creates a new Job. Check the
   previous Job has finished before retrying.

3. Verify the fence and restore. The panel stays stopped afterwards.

   <!-- e2e:bundled-db-restore -->
   ```sh
   jq -ne --arg backup "$BACKUP" '
     if ($backup | test("\\A((gameplane|before-restore)-[0-9]{8}T[0-9]{6}Z[.]dump|s3:[0-9a-f]{64})\\z"))
     then true else error("Expected an exact backup filename or full S3 snapshot ID") end'
   kubectl -n gameplane-system wait --for=condition=Ready clusters.postgresql.cnpg.io/gameplane-db --timeout=10m
   deployment=$(kubectl -n gameplane-system get deployment gameplane-api -o json)
   printf '%s\n' "$deployment" | jq -e '.spec.replicas == 0 and .metadata.annotations["gameplane.local/access-reset-protocol"] == "pending"'
   pods=$(kubectl -n gameplane-system get pods -l app.kubernetes.io/name=gameplane-api --field-selector='status.phase!=Succeeded,status.phase!=Failed' -o name)
   test -z "$pods"
   replicas=$(helm get values gameplane -n gameplane-system --all -o json | jq -er '.api.replicas | tonumber | select(. > 0)')
   test -n "$replicas"
   noted=$(kubectl -n gameplane-system get deployment gameplane-api -o jsonpath='{.metadata.annotations.gameplane\.local/replicas-before-restore}')
   if [ -n "$noted" ]; then
     test "$noted" = "$replicas"
   else
     kubectl -n gameplane-system annotate deployment gameplane-api gameplane.local/replicas-before-restore="$replicas"
   fi
   template=$(kubectl -n gameplane-system create job gameplane-db-restore-now \
     --from=cronjob/gameplane-db-restore --dry-run=client -o json)
   restore=$(printf '%s\n' "$template" | jq -e --arg backup "$BACKUP" '
     (.spec.template.spec | [.initContainers[]?, .containers[]?]) as $steps |
     if ([$steps[].name] != ["restore"] and [$steps[].name] != ["fetch","restore"]) or
        (($backup | startswith("s3:")) and ($steps | length) != 2) or
        any($steps[]; ([.env[]? | select(.name == "BACKUP")] | length) != 1)
     then error("Unexpected restore template") else . end |
     (.spec.template.spec | (.initContainers[]?, .containers[]?) |
       .env[] | select(.name == "BACKUP") | .value) = $backup |
     del(.metadata.name) | .metadata.generateName = "gameplane-db-restore-"')
   job=$(printf '%s\n' "$restore" | kubectl -n gameplane-system create -f - -o name)
   printf 'Restore started as %s\n' "$job"
   remaining=720
   while [ "$remaining" -gt 0 ]; do
     state=$(kubectl -n gameplane-system get "${job}" -o jsonpath='{.status.conditions[*].type}')
     case "$state" in *Complete*|*Failed*) break ;; esac
     remaining=$((remaining - 1))
     sleep 5
   done
   kubectl -n gameplane-system logs "${job}" --all-containers
   kubectl -n gameplane-system wait --for=condition=complete "${job}" --timeout=10s
   ```

   The Deployment annotation records the normal replica count from Helm
   across retries. The backup selection must be an exact filename or full
   snapshot ID. Go on only when the log ends with `restored` and the name of
   the backup, and the last command succeeds. Otherwise the log says why the
   job stopped: it refuses to run while the panel is still connected, when
   the backup it was asked for does not exist or cannot be read to its end,
   when another backup or restore still runs, and when the backup volume has
   no room to save what the database holds now. A restore that fails leaves
   the database as it was and the panel stopped: fix the cause and run this
   step again. Leave the maintenance release unchanged until step 6.

   **Before modifying the restored database**, use the
   [bundled PostgreSQL maintenance environment](upgrades/per-server-access.md#bundled-postgresql)
   and [verify the restored checkpoint](upgrades/per-server-access.md#restore-under-a-fence)
   against the independently stored file for that backup. Compare the
   registered cluster, namespace and server UIDs and the audit head.
   A pre-reset backup needs the fenced activation procedure first. For a
   mismatch or missing evidence, keep the API stopped and follow the recovery
   procedure to reconcile the missing history. Credential cleanup changes the
   fingerprint, so a checkpoint taken afterwards cannot verify the restore.

4. End every sign-in that the backup brought back. A backup holds the
   sign-ins, personal MCP tokens, SFTP sessions and share links as they were
   when it was made, also those that were ended since. With the panel
   stopped, nobody can use them yet:

   <!-- e2e:bundled-db-restore-cleanup -->
   ```sh
   kubectl -n gameplane-system exec -i "$(kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db,cnpg.io/instanceRole=primary -o name)" -c postgres -- psql -X -d gameplane -v ON_ERROR_STOP=1 <<'SQL'
   DO $cleanup$
   DECLARE
     ended text := to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"');
   BEGIN
     UPDATE access_reset_state SET revision = revision + 1 WHERE id = 1 AND active = 1;
     IF NOT FOUND THEN RAISE EXCEPTION 'access reset is not active'; END IF;
     DELETE FROM sessions;
     DELETE FROM api_tokens;
     DELETE FROM workload_preview_receipts;
     UPDATE member_account_invitations SET token_hash = NULL, token_issuer_id = NULL,
       expires_at = 0, attempted_at = 0, delivered = 0;
     UPDATE share_links SET revoked_at = ended WHERE revoked_at IS NULL;
     IF to_regclass('mcp_tokens') IS NOT NULL THEN
       UPDATE mcp_tokens SET revoked_at = ended WHERE revoked_at IS NULL;
     END IF;
     IF to_regclass('sftp_sessions') IS NOT NULL THEN
       UPDATE sftp_sessions SET revoked_at = ended WHERE revoked_at IS NULL;
     END IF;
   END
   $cleanup$;
   SQL
   ```

   It is one statement: when it fails, nothing is changed and the panel
   stays stopped. These commands require the current activated schema.
   Everybody signs in again afterwards and creates new shares and personal
   MCP tokens. Review pending accounts before issuing fresh setup links.
   Keep their invitation rows so the accounts stay disabled.

5. Review the accounts and what they may do. The backup also brought back
   accounts and grants that were removed since:

   <!-- e2e:bundled-db-restore-review -->
   ```sh
   kubectl -n gameplane-system exec -i "$(kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db,cnpg.io/instanceRole=primary -o name)" -c postgres -- \
     psql -X -d gameplane -v ON_ERROR_STOP=1 <<'SQL'
   SELECT u.id, u.username, u.role, u.suspended, b.binding_kind, b.role_name,
          b.cluster, b.namespace, b.registration_uid, b.namespace_uid
     FROM users u LEFT JOIN user_role_bindings b ON b.user_id = u.id ORDER BY 1, 5, 6, 7, 8;
   SELECT m.user_id, m.cluster, m.namespace, m.server_name, m.registration_uid,
          m.namespace_uid, m.server_uid, m.grants, r.role_id
     FROM server_access_memberships m LEFT JOIN server_access_member_roles r
       USING (user_id, registration_uid, namespace_uid, server_uid) ORDER BY 1, 2, 3, 4;
   SELECT subject_user, subject_role, registration_uid, namespace_uid, server_uid, action, selectors FROM access_blocks;
   SELECT role_name, server_role_id FROM workload_role_inheritance;
   SELECT user_id, issuer_id, primary_role, targets FROM member_account_invitations;
   SQL
   ```

   Compare these records with the independent inventory as described in step 3
   of [the recovery order](#database-loss-and-recovery-order). Check role
   definitions, inherited access, direct grants, Blocks, ownership, pending
   reviews and template decisions. Record every correction in the incident log.
   Set `ACCOUNT_ID` and `ACCOUNT` to the verified ID and username for each
   operation. Check ownership before deleting an account. For administrator
   changes, preserve a usable primary administrator and use the protected panel
   controls behind the fence. To remove a non-admin account, run the following.

   <!-- e2e:bundled-db-restore-remove-account -->
   ```sh
   kubectl -n gameplane-system exec -i "$(kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db,cnpg.io/instanceRole=primary -o name)" -c postgres -- \
     psql -X -d gameplane -q -v ON_ERROR_STOP=1 -v account="${ACCOUNT:?set ACCOUNT}" -v account_id="${ACCOUNT_ID:?set ACCOUNT_ID}" <<'SQL'
   SELECT set_config('recovery.account', :'account', false), set_config('recovery.account_id', :'account_id', false);
   DO $remove$
   DECLARE
     account bigint := current_setting('recovery.account_id')::bigint;
     owned text;
   BEGIN
     IF NOT EXISTS (SELECT 1 FROM users WHERE id = account AND username = current_setting('recovery.account') AND role <> 'admin') THEN
       RAISE EXCEPTION 'expected a matching non-admin account';
     END IF;
     UPDATE access_reset_state SET revision = revision + 1 WHERE id = 1 AND active = 1;
     IF NOT FOUND THEN RAISE EXCEPTION 'access reset is not active'; END IF;
     UPDATE access_reset_review SET disposition = 'account-deleted', decided_by = NULL,
       decided_at = to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
       WHERE subject_id = account AND disposition = 'pending';
     UPDATE member_account_invitations SET issuer_id = NULLIF(issuer_id, account),
       token_issuer_id = NULL, token_hash = NULL, expires_at = 0, attempted_at = 0, delivered = 0
       WHERE issuer_id = account OR token_issuer_id = account;
     DELETE FROM access_blocks WHERE subject_user = account;
     DELETE FROM workload_preview_receipts WHERE actor_id = account;
     UPDATE share_links SET revoked_at = to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
       WHERE created_by = account AND revoked_at IS NULL;
     FOREACH owned IN ARRAY ARRAY['oidc_links', 'user_preferences', 'sessions', 'api_tokens', 'mcp_tokens',
       'sftp_ssh_keys', 'sftp_passwords', 'sftp_sessions', 'user_installed_themes', 'user_role_bindings',
       'telemetry_notice_acks', 'member_account_invitations', 'server_access_member_roles', 'server_access_memberships']
     LOOP
       IF to_regclass(owned) IS NOT NULL THEN
         EXECUTE format('DELETE FROM %I WHERE user_id = $1', owned) USING account;
       END IF;
     END LOOP;
     DELETE FROM users WHERE id = account;
   END
   $remove$;
   SQL
   ```

   The account loses its sign-ins, credentials, shares, memberships, Blocks,
   role bindings and preferences. Pending review items close as
   `account-deleted`. Prior decisions remain. An invitation issued by the
   deleted account still holds its recipient inactive until a primary admin
   reviews and renews it.

   To remove one `workload` binding, set `ROLE`, `CLUSTER`, `NAMESPACE`,
   `REGISTRATION_UID` and `NAMESPACE_UID` from that binding. For a whole-cluster
   binding set `NAMESPACE='*'` and `NAMESPACE_UID=''`. A `primary` binding
   represents the account's panel role. Both removal commands leave it intact.

   <!-- e2e:bundled-db-restore-remove-grant -->
   ```sh
   kubectl -n gameplane-system exec -i "$(kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db,cnpg.io/instanceRole=primary -o name)" -c postgres -- \
     psql -X -d gameplane -q -v ON_ERROR_STOP=1 -v account="${ACCOUNT:?set ACCOUNT}" -v account_id="${ACCOUNT_ID:?set ACCOUNT_ID}" -v role="${ROLE:?set ROLE}" \
     -v registration_uid="${REGISTRATION_UID:?set REGISTRATION_UID}" -v namespace_uid="${NAMESPACE_UID?set NAMESPACE_UID}" \
     -v cluster="${CLUSTER:?set CLUSTER to the cluster of the grant}" -v namespace="${NAMESPACE:?set NAMESPACE to the namespace of the grant}" <<'SQL'
   SELECT set_config('recovery.account', :'account', false) AS account, set_config('recovery.role', :'role', false) AS role,
     set_config('recovery.account_id', :'account_id', false), set_config('recovery.registration_uid', :'registration_uid', false),
     set_config('recovery.namespace_uid', :'namespace_uid', false),
     set_config('recovery.cluster', :'cluster', false) AS cluster, set_config('recovery.namespace', :'namespace', false) AS namespace;
   DO $remove$
   DECLARE
     removed int;
   BEGIN
     DELETE FROM user_role_bindings
       WHERE binding_kind = 'workload' AND role_name = current_setting('recovery.role') AND cluster = current_setting('recovery.cluster')
         AND namespace = current_setting('recovery.namespace')
         AND registration_uid = current_setting('recovery.registration_uid') AND namespace_uid = current_setting('recovery.namespace_uid')
         AND user_id = current_setting('recovery.account_id')::bigint
         AND user_id IN (SELECT id FROM users WHERE username = current_setting('recovery.account'));
     GET DIAGNOSTICS removed = ROW_COUNT;
     IF removed <> 1 THEN
       RAISE EXCEPTION 'expected exactly one matching workload binding';
     END IF;
     UPDATE access_reset_state SET revision = revision + 1 WHERE id = 1 AND active = 1;
     IF NOT FOUND THEN RAISE EXCEPTION 'access reset is not active'; END IF;
   END
   $remove$;
   SQL
   ```

   This removes exactly one matching binding. Other clusters and namespaces
   retain their grants. Only if the account must lose **every workload binding**
   of `ROLE` across all clusters and namespaces, run the following.

   <!-- e2e:bundled-db-restore-remove-role -->
   ```sh
   kubectl -n gameplane-system exec -i "$(kubectl -n gameplane-system get pods -l cnpg.io/cluster=gameplane-db,cnpg.io/instanceRole=primary -o name)" -c postgres -- \
     psql -X -d gameplane -v ON_ERROR_STOP=1 -v account="${ACCOUNT:?set ACCOUNT}" -v account_id="${ACCOUNT_ID:?set ACCOUNT_ID}" -v role="${ROLE:?set ROLE}" <<'SQL'
   SELECT set_config('recovery.account', :'account', false), set_config('recovery.account_id', :'account_id', false),
     set_config('recovery.role', :'role', false);
   DO $remove$
   DECLARE
     removed record;
   BEGIN
     FOR removed IN DELETE FROM user_role_bindings
       WHERE binding_kind = 'workload' AND role_name = current_setting('recovery.role')
         AND user_id = current_setting('recovery.account_id')::bigint
         AND user_id IN (SELECT id FROM users WHERE username = current_setting('recovery.account'))
       RETURNING cluster, namespace
     LOOP
       RAISE NOTICE 'removed binding on %/%', removed.cluster, removed.namespace;
     END LOOP;
     IF NOT FOUND THEN RAISE EXCEPTION 'no matching workload bindings'; END IF;
     UPDATE access_reset_state SET revision = revision + 1 WHERE id = 1 AND active = 1;
     IF NOT FOUND THEN RAISE EXCEPTION 'access reset is not active'; END IF;
   END
   $remove$;
   SQL
   ```

   It lists the cluster and namespace of each grant it removed.

   SFTP passwords, SSH keys and service tokens that were removed or revoked
   since the backup are back as well (`sftp_passwords`, `sftp_ssh_keys`,
   `sftp_service_tokens`). Reconcile them against the independent revocation
   list. Retain service-token revocation records and rotate stale seed Secrets.
   Review single sign-on access at your provider too.

6. Keep ingress and ordinary sign-ins blocked. While the API is still stopped,
   [take a new checkpoint](upgrades/per-server-access.md#refresh-the-recovery-checkpoint)
   and matching backup after cleanup. Keep both outside the cluster alongside
   the originals. Run `access-reset verify-recovery` with the new checkpoint
   and the same trusted settings. Stop on any mismatch. Set `VERIFIED_POLICY`
   to the returned `policy` digest and start the panel for the remaining
   administrator checks. Never use `fresh` or the pre-cleanup digest here.

   <!-- e2e:bundled-db-restore-start -->
   ```sh
   : "${VERIFIED_POLICY:?set VERIFIED_POLICY}"
   test "${#VERIFIED_POLICY}" = 64 && printf '%s\n' "$VERIFIED_POLICY" | grep -Eq '^[0-9a-f]{64}$' || {
     echo 'Expected a verified policy digest' >&2
     exit 1
   }
   deployment=$(kubectl -n gameplane-system get deployment gameplane-api -o json)
   printf '%s\n' "$deployment" | jq -e '.spec.replicas == 0 and .metadata.annotations["gameplane.local/access-reset-protocol"] == "pending"'
   pods=$(kubectl -n gameplane-system get pods -l app.kubernetes.io/name=gameplane-api --field-selector='status.phase!=Succeeded,status.phase!=Failed' -o name)
   test -z "$pods"
   replicas=$(kubectl -n gameplane-system get deployment gameplane-api -o jsonpath='{.metadata.annotations.gameplane\.local/replicas-before-restore}')
   desired=$(helm get values gameplane -n gameplane-system --all -o json | jq -er '.api.replicas | tonumber | select(. > 0)')
   test "${replicas:?step 3 did not record the replica count}" = "$desired"
   helm upgrade gameplane "${PANEL_CHART:?set PANEL_CHART}" -n gameplane-system --reuse-values \
     --set api.accessMaintenance=false --set-string "api.accessResetCheckpoint=$VERIFIED_POLICY" --wait --timeout 10m
   kubectl -n gameplane-system rollout status deployment/gameplane-api --timeout=5m
   test "$(kubectl -n gameplane-system get deployment gameplane-api -o jsonpath='{.spec.replicas}')" = "$replicas"
   kubectl -n gameplane-system annotate deployment gameplane-api gameplane.local/replicas-before-restore-
   ```

   Use the access editors to reconcile direct assignments, role definitions,
   Blocks and outstanding decisions. Check users, roles and grants once more
   as steps 6 and 7 of the recovery order describe. Retain a new verified
   backup and checkpoint for the reconciled state before reopening.

The restore job first saves what the database held to
`before-restore-<time>.dump` on the backup volume, so a restore of the wrong
backup can be undone by restoring that file. The restore job can load a dump
from an older release. Use the matching recovery tools to verify its schema
and complete any required [fenced upgrade](upgrades/per-server-access.md#fence-and-activate)
before cleanup. A backup made by a newer Gameplane is unsupported.

A backup, its S3 step, the cleanup of old files and a restore never run at the
same time: each waits up to ten minutes for the other and then fails. The
nightly backup can therefore stay on during a recovery. While the database is
empty and backups exist, on the volume or on S3, the nightly backup fails on
purpose, so that it cannot replace them.

CI runs the marked command blocks after losing the database and its volumes
and again from S3 after also losing the backup volume. It checks that the
replacement database stays empty until restore and the API stays stopped
through a failed restore and a retry. The drill verifies the original
checkpoint, checks that cleanup invalidates it and starts the original
number of Pods only after verifying the new checkpoint. A sign-in, a personal MCP
token, a share link, an SFTP session, an account and a grant from the backup
that were ended or removed since cannot be used afterwards
(`TestBundledDB_Recovery`).

## Database outage

Stop or restrict panel traffic and identify whether the database is unreachable,
out of space, locked or corrupt. Preserve logs and the failed storage before
changing it. Restore database connectivity/capacity first when the original
database is intact; do not initialize an empty database or bootstrap new users
as a connectivity repair. Verify readiness, login, scoped access and registered
cluster operations before reopening access.

Game Pods and the Kubernetes operator can continue independently of the panel.
Do not assume this proves game health: check Kubernetes events, game process
state and saves through the operational access available during the outage.

## Database loss and recovery order

Choose the branch that matches the failed domain. Each branch restores only
that domain, and none requires recreating live games.

```mermaid
flowchart TD
  incident["Panel incident"] --> what{"Failed domain"}
  what -- "SQL unreachable, full or locked, data intact" --> conn["Restore connectivity or capacity; do not bootstrap a new database"]
  what -- "SQL lost or corrupt" --> fence["Stop all API writers and fence the old database"]
  what -- "Management key missing or wrong" --> keep["Keep the panel stopped"]
  conn --> verify["Verify readiness, login and cluster operations"]
  fence --> restore["Restore a verified backup to a working copy"]
  restore --> reconcile["Reconcile users, grants and UIDs with the external inventory"]
  reconcile --> invalidate["Delete sessions, clear api_tokens and revoke share links"]
  invalidate --> start["Start one API with --panel-key-provisioned and the original key"]
  keep --> recover{"Original paired key recoverable?"}
  recover -- yes --> start
  recover -- no --> rebuild["Treat encrypted credentials as lost; rebuild under a reviewed plan"]
  start --> verify
  verify --> reopen["Reopen access"]
```

1. Restrict external panel access and stop **all** API writers. Fence the old
   database instance so it cannot resume writing. Record incident/recovery start
   time and live GameServer/PVC/Pod UIDs, container IDs and restart counts. Keep
   the operator and healthy game Pods running when only panel SQL was lost.
2. Preserve the failed database and audit evidence. Select a verified backup or
   PostgreSQL recovery point, its software/schema version, and the matching
   standalone key version. Copy the backup into a new working location; keep
   the original immutable. Restore database file ownership/permissions and
   verify integrity before starting the API. For an activated backup,
   [verify the access checkpoint](upgrades/per-server-access.md#restore-under-a-fence)
   against the independent record **before** changing grants or credentials.
   A pre-reset backup requires fenced activation.
3. With every API stopped, reconcile authorization on the **working copy**.
   An old backup can resurrect users, grants and credentials revoked later.
   Compare the external authorization/revocation inventory, disable/remove stale
   accounts and grants, and replace compromised credentials. Review SSO/provider
   access too. Preserve original audit rows and record recovery actions in a
   separate incident log. Preserve the original audit chain.
4. Invalidate restored bearer access according to the recovery policy. The drill
   deletes all restored `sessions`, clears the reserved `api_tokens` table, and
   sets `share_links.revoked_at` for every active link. Personal MCP tokens
   are bearer access too: a token that was revoked after the backup is valid
   again, so revoke them all. Do this offline in one transaction, on the
   working copy:

   ```sql
   BEGIN;
   DELETE FROM sessions;
   DELETE FROM api_tokens;
   DELETE FROM workload_preview_receipts;
   UPDATE member_account_invitations SET token_hash = NULL, token_issuer_id = NULL,
     expires_at = 0, attempted_at = 0, delivered = 0;
   UPDATE share_links SET revoked_at = '<actual recovery time in RFC3339 UTC>'
     WHERE revoked_at IS NULL;
   UPDATE mcp_tokens SET revoked_at = '<actual recovery time in RFC3339 UTC>'
     WHERE revoked_at IS NULL;
   UPDATE sftp_sessions SET revoked_at = '<actual recovery time in RFC3339 UTC>'
     WHERE revoked_at IS NULL;
   COMMIT;
   ```

   Replace the timestamp placeholder before execution. Retain the archive as
   evidence, protect access to it, and tell users that they must log in again and
   recreate shares and personal MCP tokens. SFTP passwords and SSH keys come
   back as they were too: remove those that were removed since
   (`sftp_passwords`, `sftp_ssh_keys`). Use these statements only on the
   current activated schema. Keep invitation rows in place and review their
   intended targets before sending fresh setup links.
   API-token issuance is not implemented; `api_tokens` is reserved.
   Do not run cleanup against the evidence archive.
5. Mount the original standalone management key read-only from separate custody.
   For standalone recovery, start with `--panel-key-provisioned` and set
   `--panel-key-file` to that mounted original key; this prevents startup from
   generating a replacement if the key is missing.
   In combined mode, restore/validate required Kubernetes management objects and
   Secrets through the cluster's recovery process instead. Start one API using
   compatible software and the restored database; inspect migration/startup
   results before exposing it. A wrong/missing key is a hard failure, not a reason
   to replace the key or discard encrypted rows.
6. Reconcile the panel's inventory against each target cluster. Check the actual
   registered cluster endpoint/identity and credential-backed API operations.
   Compare GameServer, PVC and Pod UIDs with the recorded inventory. Verify
   each owner and direct membership against the intended account. Follow the
   [access recovery procedure](upgrades/per-server-access.md#restore-under-a-fence)
   to reconcile later decisions before reopening. Names alone do not
   establish identity or ownership. Resolve deleted/recreated resources, dangling
   references and reused numeric user IDs before granting access. Do not recreate
   live workloads merely to make stale panel records appear consistent.
7. Verify restored administrators and restricted users, role definitions, scoped
   allow/deny behavior, old-cookie/share denial, cluster credentials and audit
   history/integrity. Confirm game Pod/container identities and persistent save
   markers remain intact and games continue progressing. Reopen access only
   after these checks; record completion time and any lost post-backup changes.
8. Record achieved recovery-point age and RTO, compare with the selected targets,
   and retain the drill/incident report without passwords, keys, kubeconfigs,
   session cookies or share tokens. Take a new protected backup after the intended
   authorization and credential state has been restored.

## Missing or wrong management key

Keep the panel stopped. Recover the exact key version paired with the chosen
database backup from separate custody. Existing encrypted credentials cannot be
recovered by generating a new random key. With `--panel-key-provisioned`, startup
rejects a missing file with `provisioned management key is missing` and never
creates a replacement, regardless of database contents. Without provisioned mode,
a database containing management secrets or key-state records requires its key
and a missing file reports `management encryption key is missing`; when neither
is present, startup can generate a new key. Recovery must use provisioned mode
to avoid that fallback. An inactive/wrong key for a recorded key identity reports
`management encryption key is inactive`. Other corruption
may fail authentication of encrypted records. None is permission to serve partial
management state.

If the matching key is irretrievably lost, retain the database/audit archive and
treat the encrypted credentials as lost. Recover them from their original issuers
or reissue/re-register them under an explicitly reviewed rebuild plan. Reconcile
users, grants and Kubernetes identities before exposing a rebuilt panel. A game
backup cannot recover this key or the encrypted management credentials.

## Automated CI drill and measured results

`TestPanel_OfflineRecovery` runs in the amd64 `recovery` E2E bucket. It uses a
unique namespace, its own standalone API from the built image, separate database
and archive PVCs, separate original/wrong key Secrets and a private login budget.
The API has no Kubernetes service-account token: reading the existing GameServer
through a registered cluster proves the restored encrypted kubeconfig works.

The fixture seeds a custom role, a user with a scoped grant, a registration,
sessions, a share and audit events. It stops the API, takes a consistent archive,
mounts the archive read-only, creates a post-backup user, then deletes the working
database. It restores a copy, invalidates restored bearers while preserving audit
rows and the archive digest, and checks wrong-key startup exits without a successful
HTTP response during the startup probe. With the original key it checks login,
allow/deny permissions, registration-backed reads, old-cookie/share denial and
loss of the deliberately post-backup user. A busybox workload retains its Pod UID,
container ID/restart count and persistent marker while its counter advances.

The `panel-recovery-<arch>-<attempt>` CI artifact contains JSON with:

- `recovery_point_age_at_loss_seconds`: age of the completed fixture backup when
  the working database was lost. This measures the fixture's recovery point;
  post-backup changes are deliberately absent after restore.
- `rto_seconds`: time from simulated loss through restoration and acceptance
  checks, **including** the negative wrong-key trial. Cluster/bootstrap setup and
  backup creation precede this clock.
- Check results, archive/audit digests and row counts, and game identity evidence.

The report records actual run values; no benchmark values are hard-coded here.
A failed run writes a partial report with `passed: false`; missing timing fields
mean that stage was not reached. The artifact contains no keys or raw database
rows. Use repeated passing runs and your own production-shaped drills to select
and demonstrate targets. This fixture covers SQLite panel recovery, not storage
cluster loss, PostgreSQL failover, a particular game's save format, or a complete
Kubernetes disaster recovery exercise.

## PostgreSQL physical recovery

### Active-active API state

All API replicas must use the same writable PostgreSQL database and schema,
the same configuration and credentials, and the same trusted ingress proxy
ranges. For a multi-host DSN use `target_session_attrs=read-write` so pgx
can select a writable host. The API checks PostgreSQL's transaction mode
on each new connection and each checkout from its pool. A reachable but
read-only endpoint fails readiness and cannot authorize a new request or
revalidate an existing stream. The database platform still must fence the
old primary before promoting another one. A
chart-managed HA Pod starts with `--postgres-ha-protocol=1`. A legacy
binary rejects this flag before opening the database. To downgrade to a
version without this protocol, return to one writer before changing images. A
session created on either API works on both, and logout and credential changes
affect the next request on either replica. Long-lived consoles, event streams
and transfers recheck their session and permissions every five seconds. Each
stream authorized through GameServer ownership or collaboration adds one
Kubernetes GET per check on the selected cluster to verify the original UID and
current grant. Namespace-wide permissions require only the database check.
A revoked grant or failed lookup cancels the stream on that check. The database
and Kubernetes reads share a five-second deadline, so an outage just after a
successful check can take up to ten seconds to cancel the stream. Provider edits,
Secret rotation and redirect changes are read on the next dashboard-managed OIDC
handshake.

The API persists login-device signatures and rate budgets with the rest of the
database. Preserve these tables in backups. To invalidate known-device cookies
after disaster recovery, stop all API replicas, delete the `login_device` row
from `api_runtime_keys`, then restart. A recognized device bypasses only the
per-account password budget and still needs the password and per-IP budget.

Each install elects one replica for notification watches, session and budget
cleanup, usage reports, and audit retention. Reserve capacity for one additional
database connection per active leader. The leader holds a read-committed
transaction advisory lock for its tenure and heartbeats every two seconds.
The database or pooler's maximum transaction age must accommodate this
connection. After a backend loss, the replica cancels these workers and the
standby retries election every two seconds. A prior worker can still have a
request in flight. PostgreSQL reserves each notification's cluster, object UID,
resource version, event type and sink before delivery, so overlapping workers
cannot start two deliveries of the same observation. Claims expire after seven
days. An API crash between reservation and delivery can lose that notification.
HTTP or SMTP retries after an ambiguous transport response can still duplicate
a message at the receiver. Telemetry claims each report slot in SQL, retention
uses the audit-chain lock, and expired session/budget deletion is idempotent.
Fence the old writable primary before
enabling the new primary.

### Physical recovery drill

The PostgreSQL CI lane runs the release API image with one writer. After the
availability and Secret checks, the dedicated PITR step takes a physical base
backup, writes authorization state, creates a named WAL restore point, and
records a subsequent revocation and a user created after that point. It fences
the old API and database before promoting a copy from WAL. In the isolated
cluster it keeps the old database claim for inspection. In production, retain
the physical backup and archived WAL on storage independent of the database.

Before reconnecting the API, the drill reapplies the recorded IdP revocation
and invalidates restored sessions, tokens and shares. It then checks positive
and denied requests, the old session, the audit chain, the owner on the live
GameServer, the agent credential and a retained world marker. The CI log
records the PostgreSQL target LSN, elapsed recovery-point age, time from loss
to restored authorization and game verification, and the retained resource
UIDs. Use actual successful job output when reporting recovery measurements.

During physical recovery, fence every API process and the old writable
PostgreSQL primary. Keep ingress closed while you reconcile IdP subjects,
owners and grants with the external revocation record, invalidate sessions
and API tokens, revoke share links and rotate the login-device key. Validate
a permitted action and a denied action against the recovered account. Check
the agent client certificate and CA, then read a known world marker through
the agent. The drill restores onto a separate PVC and samples the running
game throughout the outage. Its largest sampling gap bounds what the probe
can observe.

Start one API against the recovered primary. After verifying the audit chain,
live game identity and retained claims, native PostgreSQL deployments can
resume their configured replica count. The HA CI drill exercises a two-writer
rolling upgrade, session revocation, election after replica loss, loss of one
worker node and a PostgreSQL outage in a separate three-node cluster.
