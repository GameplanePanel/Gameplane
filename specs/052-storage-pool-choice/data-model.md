# Data model: storage choice for game servers

No database change.

## GameServer (CRD `gameservers.gameplane.local`)

| Field | Change | Rules |
|---|---|---|
| `spec.storage.storageClassName` | none (exists) | Absent = default. Through the API: must exist at creation when the list is readable; cannot change after creation. |
| `status.storageClassName` | new, optional string | Class of the `<server>-data` PVC. Set from the live PVC on every reconcile; empty while the PVC does not exist or has no class. Never read back as input. |

## Which class a volume gets

Evaluated only when the PVC is created.

| Order | Data PVC | Extra and mod PVCs |
|---|---|---|
| 1 | server `spec.storage.storageClassName` | server `spec.storage.storageClassName` |
| 2 | template `spec.storage.storageClassName` | **class of the server's data PVC, when not empty (new)** |
| 3 | operator `--game-data-storage-class` | template `spec.storage.storageClassName` |
| 4 | cluster default | operator `--game-data-storage-class`, then cluster default |

Volume-snapshot restore: the new server's `spec.storage.storageClassName` is set to the class of the source's data PVC when that PVC exists and has one; otherwise the copied spec is unchanged.

## Storage class list (API read model, not stored)

| Field | Meaning |
|---|---|
| `available` | false when the cluster refused or failed the read |
| `defaultName` | class a server without an explicit or template class gets; empty when none or unknown |
| `defaultSource` | `install`, `cluster`, `none` or `unknown` |
| `items[]` | `name`, `provisioner`, `clusterDefault`; sorted by name |

## Wizard state

`storageClass: string`, empty = default. Reset to empty when the target cluster changes. Kept when the template changes, since it does not depend on the template.
