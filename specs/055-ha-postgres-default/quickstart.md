# Quickstart: check the feature on a cluster

For a disposable cluster with 3 workers and a default storage class. Expected results follow each step. Values: [contracts/chart-values.md](contracts/chart-values.md).

```sh
NS=gameplane-system
CHART=charts/gameplane        # or the released chart
DB=clusters.postgresql.cnpg.io/gameplane-db
```

## 1. Missing component

```sh
helm install gameplane $CHART -n $NS --create-namespace
```

Stops and names CloudNativePG and `api.db.driver=sqlite`. `kubectl get namespace $NS` finds nothing.

## 2. New install

```sh
helm install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts \
  --version <documented version> -n cnpg-system --create-namespace --wait
helm install gameplane $CHART -n $NS --create-namespace --wait
kubectl -n $NS get $DB
kubectl -n $NS get pods -l cnpg.io/cluster=gameplane-db -o wide
```

3 of 3 ready, on three workers. `--wait` returns. Create the first administrator and sign in.

## 3. Lose the main copy

Create users in a loop through the API. Meanwhile delete the Pod named by `kubectl -n $NS get $DB -o jsonpath='{.status.currentPrimary}'`, then in a second round stop its machine.

Writes return within 30 seconds, or 3 minutes for the machine. Every user the API confirmed exists.

## 4. Backup and restore

```sh
kubectl -n $NS get jobs
```

`gameplane-db-first-backup` is complete. Delete a user, then follow [the restore procedure](contracts/backup-restore.md#documented-procedure). The user is back, and the audit log verifies. Without scaling the panel down first, the job refuses.

Repeat after `kubectl -n $NS delete $DB`, and once more in a new cluster from S3.

## 5. Uninstall and install again

`helm uninstall` lists the database and the backup volume as kept. Installing again finds the same users.

## 6. Existing SQLite panel

On a clean namespace, install the last published release with no database value, create users and settings, then upgrade to `$CHART` four times from a fresh start: no flag, `--reuse-values`, `--reset-values`, `--reset-then-reuse-values`.

Each time: same users, settings, sessions and audit log, `kubectl -n $NS get $DB` finds nothing.

```sh
helm template gameplane $CHART -n $NS
```

Stops and names `api.db.driver`. With `--set api.db.driver=sqlite` it renders, and applying it keeps the data.

## 7. Version move

Install with `--set api.db.bundled.postgresVersion=17`, then upgrade with `18`. The data is there, and 3 of 3 copies return. An upgrade without the value stays on 18.

## 8. One copy, standalone, other databases

- `--set api.db.bundled.instances=1`: 1 of 1, and `kubectl drain` is not blocked by a disruption budget. Setting 3 later adds two copies.
- `-f examples/standalone-panel-values.yaml`, which leaves the driver empty: same result as step 2.
- `--set api.db.driver=sqlite`, and an own PostgreSQL through `existingSecret`, on a cluster without CloudNativePG: both install.

## 9. After 90 days, in a minute

Delete the Secrets `gameplane-db-ca` and `gameplane-db-server`, wait until they exist again, and end the panel's connections. The panel connects again without a restart.
