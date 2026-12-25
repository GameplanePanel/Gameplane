# Contract: operator

- **CRD**: adds `status.storageClassName` (optional string). No spec change, no new validation rule. `make generate && make manifests` output is committed with it.
- **Creating PVCs**: order as in `../data-model.md`. Existing PVCs are never modified.
- **Status**: written from the live data PVC. A PVC read error keeps the previous value and does not fail the reconcile.
- **Volume-snapshot restore**: sets the class on the new server before it is created. A missing source PVC is not an error.
- **RBAC**: none added; the operator already reads PVCs and StorageClasses.
- **GitOps**: manifests that set `spec.storage.storageClassName` behave as today, including edits after creation.
