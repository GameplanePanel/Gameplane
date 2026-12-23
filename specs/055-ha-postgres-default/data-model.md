# Data model: New installs on a highly available PostgreSQL

No Gameplane CRD and no SQL table changes. The feature adds Kubernetes objects.

## Objects

All in the release namespace, with fixed names. One release per namespace, as today.

| Object | Name | Made by | On uninstall |
|---|---|---|---|
| `Cluster` (postgresql.cnpg.io/v1) | `gameplane-db` | chart | kept |
| Database volumes | `gameplane-db-<n>` | CloudNativePG | kept with the `Cluster` |
| Login Secret | `gameplane-db-app` | CloudNativePG | kept with the `Cluster` |
| CA Secret | `gameplane-db-ca` | CloudNativePG | kept with the `Cluster` |
| Services | `gameplane-db-rw`, `-ro`, `-r` | CloudNativePG | kept with the `Cluster` |
| Backup volume | `gameplane-db-backups` | chart | kept |
| `CronJob`, daily | `gameplane-db-backup` | chart | removed |
| `CronJob`, suspended | `gameplane-db-restore` | chart | removed |
| `Job`, new installs only | `gameplane-db-first-backup` | chart | removed |
| `NetworkPolicy` | `gameplane-db` | chart | removed |
| `ValidatingAdmissionPolicy` and binding | `db-major.<release>.<namespace>` | chart | removed |

Deleting the `Cluster` or the namespace deletes the database volumes. Deleting on purpose is one documented command per object.

## Database choice

| Field | Values |
|---|---|
| driver | `sqlite`, `postgres` |
| bundled | true or false |
| secret, key | where the connection string is |
| reason | `set`, `existing-sqlite`, `existing-bundled`, `new` |

`reason` is shown in the install notes. Rules: [contracts/database-choice.md](contracts/database-choice.md).

## Annotations on the `Cluster`

| Annotation | Meaning |
|---|---|
| `gameplane.local/postgres-major` | Major version of the image. Read back on later upgrades. |
| `gameplane.local/requested-major` | Present only when `postgresVersion` is set. The admission policy accepts a new major version only when this equals it. |

## Backup file

| Field | Value |
|---|---|
| name | `gameplane-<UTC time>.dump`, `before-restore-<UTC time>.dump` for the copy a restore saves first |
| format | `pg_dump` custom format, without owners and rights |
| mode | 0600, owned by the job's user |
| life | 7 days by default. The newest file is never deleted. |

A file contains password hashes, sessions and, for a standalone panel, encrypted cluster credentials. It never contains the encryption key.

## States of the bundled database

```mermaid
stateDiagram-v2
    [*] --> Creating: new install
    Creating --> Healthy: all copies ready
    Healthy --> Degraded: a copy is lost, writes go on
    Degraded --> Healthy: copy rebuilt
    Degraded --> ReadOnly: two of three lost
    ReadOnly --> Degraded: a copy returns
    Healthy --> Moving: postgresVersion set
    Moving --> Healthy: new version running
    Healthy --> Kept: helm uninstall
    Kept --> Healthy: install again
```

In `ReadOnly` the panel answers reads and does not confirm writes.
