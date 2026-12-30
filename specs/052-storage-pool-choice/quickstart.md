# Quickstart: validate spec 052 on the test cluster

Prerequisites: the test cluster (never a real install) running the implementation build, an admin login, and two StorageClasses. If there is only one, copy it under another name:

```sh
kubectl get storageclass
kubectl get storageclass <existing> -o json \
  | jq '{apiVersion,kind,provisioner,parameters,reclaimPolicy,volumeBindingMode,allowVolumeExpansion,metadata:{name:"walk-hdd"}}' \
  | kubectl apply -f -
```

1. **Pick a storage.** New Server → Configure → Storage. Expect "Default (…)" preselected and `walk-hdd` listed. Pick `walk-hdd`, create `walk-a`.
   `kubectl -n gameplane-games get pvc -o custom-columns=N:.metadata.name,C:.spec.storageClassName` shows `walk-a-data` on `walk-hdd`.
2. **Default.** Create `walk-b` without touching Storage. Its PVC is on the default class and `kubectl get gameserver walk-b -o yaml` has no `storageClassName` in `spec`.
3. **Shown in settings.** Settings → Resources names the right storage for both, read-only. Change the size of `walk-a` and save: it succeeds and `spec.storage.storageClassName` is still `walk-hdd`.
4. **One storage per server.** Set the Helm value `operator.gameDataStorage.storageClassName=walk-hdd` and wait for the rollout. Switch `walk-b` (a Minecraft server) to another mod loader: the new mod PVC is on the old default, like its data. A new server's dropdown reads "Default (walk-hdd)".
5. **Limited user.** As a user who can only create servers in `gameplane-games`, the dropdown lists the same storages.
6. **Unknown name.** Pick "Type a name", enter `nope`: a warning appears and creation is allowed. The server shows `PVCProvisioningFailed` naming `nope`. Delete it.
7. **List unavailable.** On a registered remote cluster whose credentials cannot list StorageClasses, the wizard shows the text box; creating on the default works.
8. **Move by hand.** Back up `walk-b` with restic, create `walk-c` on another storage, restore the backup onto `walk-c`: the world is there.

Clean up: delete the three servers, restore the Helm value, `kubectl delete storageclass walk-hdd`.

Expected API and UI details: [contracts/api.md](contracts/api.md), [contracts/ui.md](contracts/ui.md).
