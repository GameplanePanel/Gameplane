# Research: storage choice for game servers

Checked against `master` at `3a8c674`.

## R1. What already exists

- **Decision**: reuse `GameServer.spec.storage.storageClassName`; no new spec field.
- **Rationale**: the operator already applies it to the data PVC (`reconcilePVC`), extra PVCs (`reconcileExtraPVCs`) and mod PVCs (`reconcileModPVC`), with precedence server, template, `--game-data-storage-class`, cluster default. The `operator` e2e bucket covers all four steps. No module in the module repository sets a class.
- **Alternatives**: a "storage pool" CRD with friendly names. Rejected: a second name for something Kubernetes already names, and one more object to manage.

## R2. How the wizard gets the list

- **Decision**: a new route `GET /storage-classes`, permission `servers:write` for the selected cluster and namespace.
- **Rationale**: `/cluster` needs cluster-wide `cluster:read`, which a namespace-scoped server creator does not have. The API's ClusterRole already grants `get, list, watch` on `storageclasses` (`charts/gameplane/templates/api.yaml`), so home clusters need no new grant.
- **Alternatives**: add the list to `/fleet/placements`. Rejected: it fans out to every cluster, and one slow StorageClass read would delay the whole wizard. Add it to `/cluster`: wrong permission.

## R3. Remote clusters

- **Decision**: a failed or forbidden read returns 200 with `available: false`, and the wizard falls back to the text box.
- **Rationale**: `docs/gateway-install.md` states that the supplemental inventory role needs no StorageClass enumeration, so existing registrations will be refused. Creating servers there must keep working. The docs gain the optional `list` and `get` grant.
- The remote cluster's Helm default is not visible to the central API (its `--game-data-storage-class` flag describes the home cluster). For a remote cluster the default is reported as unknown.

## R4. Naming the default

- **Decision**: home cluster: the Helm value, else the class annotated `storageclass.kubernetes.io/is-default-class: "true"`; with several, the most recently created. The dashboard puts the template's class first because it already has the template.
- **Rationale**: this is the operator's precedence. The [Kubernetes documentation](https://kubernetes.io/docs/concepts/storage/storage-classes/) says the most recently created default is used when there are several, and that a PVC without a class stays unset until a default exists.
- Note: `chooseStagingStorageClass` (upload staging) takes the alphabetically first default instead. It is left alone.

## R5. One storage per server

- **Decision**: for extra and mod PVCs, and only when the server has no explicit class, use the data PVC's class before the template and install defaults.
- **Rationale**: mod PVCs are created when a version is first selected, possibly long after the server. If the Helm default changed in between (the maintainer's case, SSD to HDD), the server would be split. With node-local storage on different nodes the pod could not be scheduled.
- An empty or unset class on the data PVC falls through to today's chain.
- The same problem exists in volume-snapshot restore: the new server's spec is copied from the original, so with no explicit class it takes the current default, while a CSI snapshot can only be restored by its own driver. The restore therefore writes the source data PVC's class into the new server's spec.

## R6. Changing the class later

- **Decision**: a changed or removed class on update is accepted and moves nothing (OD-4). The dashboard does not offer it, and `status.storageClassName` shows the real storage. No CRD immutability rule.
- **Rationale**: PVC class is immutable (`docs/install.md` says so already) and the reconciler only sets it at creation. A CEL rule would break GitOps manifests that already differ from the live volume, so kubectl keeps today's behaviour.
- Found while reading: `setStorage` in `Resources.tsx` rebuilds `spec.storage` from three fields, so editing the size drops `extra` and `dataSource`. FR-010 fixes it, otherwise the size edit would also drop the class.

## R7. Moving existing servers

- **Decision**: not planned here (OD-1). Documented by hand: the restore dialog already accepts any existing server as the target of a restic backup, so back up, create a server on the other storage, restore onto it.
- **What a move would need**: the data PVC name `<server>-data` is fixed in many places, so a move is copy, then delete and recreate the claim (or rebind the new volume), with a recovery path if it stops half way. Spec 048 designs a similar staged copy and would be the base.

## R8. Free space in the dropdown

- **Decision**: not shown.
- **Rationale**: Kubernetes has no free-space field on a StorageClass. `CSIStorageCapacity` objects exist only for drivers that publish them, and the panel's own pool figure (`done_038`) is per annotated node.

## R9. Names that are not in the list

- **Decision**: accepted with a warning in the wizard; no lookup in the API.
- **Rationale**: spec 053 lets a name be typed for something that does not exist yet. A PVC that names a missing class stays Pending, the operator already reports it as `PVCProvisioningFailed`, and it can bind once the class exists. A server created with a typo holds no data and can be deleted.
- **Alternatives**: refuse unknown names at creation. Rejected: it would make the typed entry useless when the list is readable.

## R10. Overlap with other work

- PR #1237 (spec 039) changes `web/src/routes/CreateServer.tsx`, `api/internal/handlers/cluster.go` and permissions. This spec adds its handler in a new file and keeps the wizard change to one component. If 039 merges first, the route's permission becomes its "create server" check.
- Spec 053 (cluster pickers with live data) covers existing pickers. This spec keeps the storage list and the StorageClass field; if 053 defines a shared picker, the wizard uses it. Its pickers show the text box directly when the list cannot be read, is empty or takes over 5 seconds; the wizard does the same.
