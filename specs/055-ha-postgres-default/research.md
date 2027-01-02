# Research: New installs on a highly available PostgreSQL

Tried on 2026-12-23 on a kind cluster (Kubernetes 1.34.3, 3 workers) with CloudNativePG 1.31.0, the released Gameplane v0.6.4 images and a prototype of the chart. **Tried** means it ran there. **Not tried** is said where it applies.

## R1. How the chart chooses the database

**Decision**: `api.db.driver` is empty by default. One helper decides, and every template asks that helper. The full table is in [contracts/database-choice.md](contracts/database-choice.md).

**Rationale**: the data that exists is the only reliable sign of an existing install. Helm's stored values are not: `--reset-values` drops them.

**Tried** with a v0.6.4 SQLite install that never set a database value: `helm upgrade` with no flag, `--reuse-values`, `--reset-values` and `--reset-then-reuse-values` all rendered SQLite. A real upgrade stayed on SQLite and created no bundled database. A second upgrade, and a new install over the kept volume, also rendered SQLite. A fresh cluster got the bundled database. Comparing populated data before and after was not tried and is FR-029's test.

**Alternatives**: a new value `api.db.mode` (two settings that can disagree); `.Release.IsInstall` (wrong for a reinstall over kept data, and always true in `helm template`).

### Renders that cannot see the cluster (OD-7)

Argo CD and `helm template` render without cluster access, so the volume is invisible.

- **A. Stop the render** and name the setting. The running panel is untouched. Every such render needs one more line, also for new installs.
- **B. Render the bundled database** and let the panel check for a SQLite volume at start. The panel goes down when the admin forgot the line. The SQLite claim also leaves the rendered output, and Argo CD with pruning may then delete it: only `argoCD.enabled` adds `Prune=false`, and Helm's `keep` annotation maps to protection against deleting the application, not against pruning (`docs/argocd.md`). A standalone panel also has no Kubernetes access today and would need some for this check.

**Decision**: A (OD-7). 43 lines in this repository's scripts and tests render or lint the chart offline; those that set no driver need one. Editing existing tests needs the maintainer's sign-off.

## R2. The database object

**Decision**: one `Cluster` named `gameplane-db` in the release namespace.

| Setting | Value | Why |
|---|---|---|
| copies | 3 | OD-2 |
| write confirmation | `synchronous: any 1`, `required`, from 3 copies; `preferred` with 2; none with 1 | FR-004. With 2 copies, `required` would stop writes whenever one is away. |
| spread | preferred, by hostname | FR-003 |
| disruption budget | off with 1 copy | With 1 copy the default budget blocks draining the machine. |
| updates | copies first, then a switchover | Shorter gap than restarting the main copy. |
| write-ahead log | `wal_keep_size` 128 MB, `max_wal_size` 512 MB, `max_slot_wal_keep_size` 1 GB | By default nothing limits what is kept for a copy that is away, and that can fill the disk. |
| volume | 4 GiB | Room for the log above plus data. |
| superuser access | off | The panel does not need it. |
| kept on uninstall | `helm.sh/resource-policy: keep`; with `argoCD.enabled` also `Prune=false,Delete=false` | FR-017. Deleting a `Cluster` deletes its volumes. |

**Tried**: 3 copies started with 2 confirming copies. Going from 1 to 3 copies took 50 seconds without losing the database. Uninstall kept the `Cluster` and its volumes, and a new install found the same user. The log limits were not tried.

Writes, failover and memory were measured earlier with v0.6.4: 5 seconds without writes after a killed process, about 103 seconds after a frozen machine, no confirmed write lost, 55 to 68 MB per copy, about 30 MB for CloudNativePG.

In commands, always write `clusters.postgresql.cnpg.io`: plain `cluster` means Gameplane's own `Cluster` kind.

## R3. Encrypted and verified connection

**Decision**: the API reads the connection from the Secret `gameplane-db-app` (key `uri`) that CloudNativePG creates, with `PGSSLMODE=verify-full` and `PGSSLROOTCERT` pointing to the mounted `ca.crt`. Only `ca.crt` is mounted, because the same Secret holds the CA's private key.

**Rationale**: the generated address names no TLS mode, and the PostgreSQL driver takes the missing parts from these variables. `kubectl exec ... bootstrap-admin` gets them too. **Tried** with the unchanged v0.6.4 image: connections were TLS 1.3 and verified.

**Problem seen, cause corrected on 2026-12-24**: CloudNativePG's CA is valid for 90 days and renewed 7 days before. After the CA was replaced in the prototype, every new connection of the running API failed with `failed to verify certificate`, its readiness check stayed green on the connections it still had, and a restart fixed it. The first explanation, that the API reads the file once at start, was wrong: the PostgreSQL driver already parses the connection string, and with it the CA file, for every new connection. `TestConnectReadsRenewedCA` now proves and guards that. The likely cause is the time the kubelet takes to update a mounted Secret (about a minute), during which the server already presents a certificate of the new CA. **Not tried**: how long that gap is, and whether CloudNativePG keeps the old server certificate until clients can have the new CA. T023 measures it on a cluster; if a gap remains, the fix belongs in the chart or in a retry, not in how the file is read.

**Alternatives**: certificates made by the chart (an offline render would make new ones each time); `sslmode=require` (does not check who answers, against FR-006).

**Second problem found**: `/api bootstrap-admin --help` prints the whole connection string, password included, as the default of `--db-dsn`. The default must be read after parsing instead.

**Start order**: the API starts before the database accepts connections and exits. It restarted 1 or 2 times and was ready 45 seconds after the install. It will wait up to 30 seconds before it exits, so that a normal install shows no crash.

## R4. CloudNativePG is missing or too old

**Decision**: when the bundled database is needed, stop the render unless the cluster serves `postgresql.cnpg.io/v1`, and `DatabaseRole` in it. That kind exists from 1.30.0 and not in 1.29.0, so it marks the oldest supported version without reading another product's Deployment. An offline render checks this only when capabilities are passed.

**Tried**: without CloudNativePG, `helm install` stopped with the message and created nothing, not even the namespace.

## R5. Default backups

**Decision**: a daily `CronJob` runs `pg_dump` from the same PostgreSQL image into the volume `gameplane-db-backups`, checks that the file can be read, and deletes files older than 7 days. See [contracts/backup-restore.md](contracts/backup-restore.md).

**Rationale**: no extra component, no stop, readable by any later PostgreSQL version, and about 47 kB for a small panel. **Tried**: a backup of the running panel finished within seconds.

**Problem found**: most storage classes create a volume only when a Pod first uses it. Until the first nightly backup the claim stays `Pending`, and `helm install --wait` ends in an error after its timeout. **Fix**: a new install also renders one backup job that runs at once. It is rendered only when the choice is "new", because a Job cannot be changed by a later upgrade. An offline render has no such job, so Argo CD shows the claim as pending until the first night.

**Alternatives**: CloudNativePG volume snapshots (need a snapshot driver, which k3s and many home clusters lack, and usually stay on the same storage); its Barman plugin (below).

## R6. S3 backups

**Decision**: when `api.db.bundled.backup.s3.existingSecret` is set, the same job also sends the file to S3 with restic, using the image and the Secret format game backups already use.

**Rationale**: encrypted, keeps its own 7 days, one Secret format for the user. At most one day of changes is lost.

**Alternative**: CloudNativePG's Barman Cloud plugin restores to any moment, but is another component to install and update, and its archive cannot be read by a newer PostgreSQL major version. Someone who needs that runs their own PostgreSQL, which has a tested procedure (`docs/panel-recovery.md`).

**Tried** (PR 3, a kind cluster with one copy and an S3 server in it): a backup sent to S3 on every run. With the database, its volume and the backup volume deleted, a new install plus a restore of `s3:latest` had the admin back 26 seconds after the restore was started. Three things changed on the way: the repository is created by `restic init` (asking first whether it exists retried for 15 minutes on a missing bucket), old snapshots are grouped by host and tag (the default groups by path, and every file has its own path), and a database whose panel has no user is not backed up, because the empty first backup of the new install had become the newest snapshot.

## R7. PostgreSQL versions

**Decision**: the chart maps a major version to an image pinned by digest. New installs get 18. An existing database keeps its major version until `api.db.bundled.postgresVersion` is set.

**Rationale**: changing the image to a higher major version makes CloudNativePG upgrade at once, with the database stopped. A Helm upgrade can read the live version. An offline render cannot, so an admission policy refuses a major version change unless the object also says it was asked for.

**Tried**: 17 to 18 on request took 65 seconds until the new version answered and 104 seconds until 3 copies were back, with the data present. A later upgrade without the value stayed on 18. With the chart's default raised, a Helm upgrade kept the old version, and applying an offline render was refused with the policy's message.

**Tried again** (PR 4, one copy): 17 to 18 on request answered after 36 seconds with the data present; a hand edit of the image and an applied offline render were both refused with the policy's message; a later upgrade without the value stayed on 18; asking for 17 on a database that runs 18 stops the upgrade. The policy reads the major version from the image tag, so it also holds for an image named by hand. CI repeats this on three copies and adds the way back by restore (`TestBundledDB_PostgresVersion`).

**Way back**: before the new version has started, set the old version again. After that, restore the backup taken before the move. Optimizer statistics are not carried over, so the procedure ends with `ANALYZE`.

18 rather than 19, CloudNativePG's own default, because 19 has only its first release out. CI's API suite runs on 17 today and moves to 18; the move from 17 stays covered by the version test.

## R8. Restore

**Decision**: a second, suspended `CronJob` holds the restore. The admin stops the panel, starts the job by hand and starts the panel. It refuses to run while the panel is connected, saves the current content first, and replaces everything in one transaction.

**Rationale**: the same steps work for a bad change, a lost database and a new cluster, because a new install only has to create an empty database first.

**Tried**: deleted all users, the job refused while the panel ran, then restored in under 5 seconds with the user back. The audit log check after a restore was not tried and belongs to FR-022's test.

**Tried again** (PR 3): with the database and its volume deleted, the install command plus the command block of `docs/panel-recovery.md` had the panel back in 22 seconds on one copy. The block waits for the new database itself, because the restore started before a recreated database answered. CI measures the same on three copies against SC-005 (`TestBundledDB_Recovery` logs the time), and checks the audit log after each restore.

## R9. Versions

| CloudNativePG | End of support | Kubernetes, supported | Kubernetes, tested by them |
|---|---|---|---|
| 1.31 | about June 2027 | 1.35 to 1.37 | 1.33, 1.34 |
| 1.30 | 10 March 2027 | 1.34 to 1.36 | 1.31 to 1.33, 1.37 |

Source: `docs/src/supported_releases.md` in the 1.31.0 source. The documentation installs a pinned 1.31 chart. Dependabot does not see that pin, so the CI file that installs it is the one place, and a check compares the guides with it.

## R10. Network policy

**Decision**: only the API, the backup and restore jobs, the other copies, CloudNativePG (by its Pod label, in any namespace) and Prometheus where monitoring is on may connect. It also renders for a standalone panel.

**Tried**: with the policy applied, the panel's backup worked and the cluster grew from 1 to 3 copies. **Not proven**: that others are blocked. The test cluster's network did not enforce policies, so a stranger got through. The end-to-end check runs on Cilium, as bucket `network-isolation` does.

## R11. Monitoring

CloudNativePG's Pods serve metrics on port 9187. With `serviceMonitors.enabled` the chart adds a `PodMonitor` and three alerts: fewer copies than asked for, no confirming copy, and last good backup older than 36 hours (from kube-state-metrics' last successful time of the job, as other alerts here already use that exporter). **Not tried.**

## R12. Chart size

The packaged chart grew from 184,570 to 187,415 bytes. The limit is about 196 kB.

**After the backup part (2026-12-24).** Packaged with Helm 4, as CI and the release do, the chart is 199,119 bytes with the backups of PR 3, above the 196,608 bytes a k3s `HelmChart` can embed (262,144 bytes after base64). A `helm install` from the registry has no such limit. The maintainer decided on 2026-12-24 that this feature changes nothing for it and that the size is brought back under the limit for 0.7.0 ([OD-8](OPEN-DECISIONS.md)). So the chart check of this feature does not test the size.

## R13. The 24-hour run (FR-030)

**First run: PASS.** The tool `test/e2e/cmd/db-soak` ran on the maintainer's lab cluster from 2026-12-25 22:31:59 to 2026-12-26 22:32:00 UTC. The tool and the panel were both built from commit `1d2af960b`, `master` right after pull requests 1 to 5. Chart defaults with `api.db.driver=postgres`: 3 copies, 1 confirming copy required, 4Gi each, CloudNativePG 1.31.0, PostgreSQL 18.7.

| What FR-030 asks | Measured |
|---|---|
| No lost confirmed write | 17,281 writes sent (17,280 planned), 17,268 confirmed, **0 lost**. All accounts were read back 48 times; the write at the end was confirmed and read back |
| Repeated losses of the main copy | 47, one every 30 minutes. Writes were interrupted after 8 of them, for 20 seconds at most |
| No growth in failed requests | 32 of 18,721 failed, all within 2 minutes after a loss. 0 in steady use. 19 of them were sign-ins (of 1,441) |
| No leak of database connections | Median of 3 open connections in the first and in the last third, from 1,440 readings |
| The panel itself | 1 API Pod all day, 0 restarts |

**Found on the way: the daily backup failed that night.** All three tries of the scheduled job at 03:17 UTC ended with "the database does not answer", while the panel kept writing. On a k3s test cluster a new Pod was refused for about 1.1 seconds, until the network policy knew it, and the daily job gave up at the first refusal: 1 of 3 jobs passed, and only on its third try. With a wait of up to 5 minutes 5 of 5 passed on the first try (#1456, on `release/v0.6.5`). On the lab cluster the same job with that wait then wrote its backup too. The end-to-end tests did not show this, because kind has no such delay. Neither #1452 nor #1456 changes what the run measured. It did use the code from before specs 039, 057 and 058. The maintainer decided on 2026-12-27 to repeat it before the default changes. T048 stays open until the second run passed.

**Run on the 0.7.0 code: PASS.** The same tool, unchanged, ran on the same cluster from 2026-12-29 23:05:34 to 2026-12-30 23:05:35 UTC. The tool, the chart and the panel were from commit `ab767f4e3`, the code of 0.7.0, with spec 039 and #1456 in it. Same settings and same database versions as in the first run.

| What FR-030 asks | Measured |
|---|---|
| No lost confirmed write | 17,281 writes sent (17,280 planned), 17,276 confirmed, **0 lost**. All accounts were read back 48 times; the write at the end was confirmed and read back |
| Repeated losses of the main copy | 47, one every 30 minutes. Writes were interrupted after 5 of them, for 6 seconds at most |
| No growth in failed requests | 24 of 18,720 failed, all within 2 minutes after a loss. 0 in steady use. 19 of them were sign-ins (of 1,440) |
| No leak of database connections | Median of 3 open connections in the first and in the last third, from 1,440 readings |
| The panel itself | 1 API Pod all day, 0 restarts |

The scheduled backup of that night succeeded on its first try, in 8 seconds. This run is not the repeat T048 asks for: specs 057 and 058 and the new default were not in that code. T048 stays open.
