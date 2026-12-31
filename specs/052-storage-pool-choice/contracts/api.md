# Contract: API

## `GET /storage-classes`

Query: `cluster` and `namespace`, resolved like `/servers`.
Permission: `servers:write` in that cluster and namespace. No cluster inventory permission.

```json
{
  "available": true,
  "defaultName": "ssd",
  "defaultSource": "cluster",
  "items": [
    { "name": "hdd", "provisioner": "local.csi.openebs.io", "clusterDefault": false },
    { "name": "ssd", "provisioner": "local.csi.openebs.io", "clusterDefault": true }
  ]
}
```

| `defaultSource` | When |
|---|---|
| `install` | home cluster with a Helm default; `defaultName` is that value, even if the class is missing from `items` |
| `cluster` | home cluster, no Helm default, at least one annotated class (the newest wins) |
| `none` | home cluster, no Helm default and no annotated class |
| `unknown` | remote cluster, or the list could not be read and no Helm default is known |

- Read forbidden, failed or timed out: 200 with `available: false` and `items: []`. The cause is logged, not returned.
- Unknown cluster, unavailable registration, missing permission: the same responses as `/servers`.
- Parameters, reclaim policy and annotations of a class are never returned.

## `POST /servers`

Unchanged. `spec.storage.storageClassName` is accepted as given; a class that does not exist surfaces as the `PVCProvisioningFailed` condition.

## `PUT /servers/{name}` (OD-3)

A `spec.storage.storageClassName` that differs from the live object, including added or removed, is accepted as today and moves nothing (OD-4). `status.storageClassName` keeps naming the real storage.
