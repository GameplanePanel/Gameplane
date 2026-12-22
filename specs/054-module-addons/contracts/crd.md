# Contract: Kubernetes objects and Helm values

## `ServerAddon` (`gameplane.local/v1alpha1`, namespaced)

```yaml
apiVersion: gameplane.local/v1alpha1
kind: ServerAddon
metadata: { name: my-rust-rust-admin, namespace: gameplane-games }
spec:
  serverRef: { name: my-rust }      # immutable
  addon: rust-admin                 # immutable
  enabled: true
  approved: { version: 1.0.0, abilities: ["acts:ban", "domain:discord.com"] }
  settings: { language: en }
  secretKeys: [discordWebhook]
  rules: []
  schedules: []
  resources: { programMemory: 96Mi, databaseMemory: 160Mi, storage: 1Gi }
status:
  observedGeneration: 3
  phase: "On"
  version: 1.0.0
  pendingAbilities: []
  storageBytes: 1048576
  conditions: []                    # Ready, SandboxVerified, ProgramReady, DatabaseReady
```

Validation in the CRD: immutability, list sizes, string lengths. Everything that depends on the addon is checked by the API when saving and by the operator before running.

Deletion: owner reference on the GameServer. `spec.enabled: false` removes the pods and keeps the volume. Deleting the data is an annotation with a request ID that the operator answers by deleting the volume, without asking the program (FR-034).

## `GameTemplate.status.addons[]`

`id`, `version`, `displayName`, `gameplaneMinVersion`, `digest`, `configMap`, `abilities[]`, `resources`. Written by the module controller. No new spec field.

ConfigMaps, owned by the GameTemplate, in the control-plane namespace: `<template>-addon-<id>` (`addon.yaml`), `<template>-addon-<id>-<component>` (code, gzip). Both immutable; the name carries a short content hash.

## Policy ConfigMap

`gameplane-addon-policy`, control-plane namespace of every cluster, written by the API:

```yaml
data:
  revision: "12"
  policy.json: |
    {"blockedAddons":["other/thing"],"blockComponents":false,"blockPrograms":false,
     "blockOutbound":false,"trustedDomains":["discord.com","api.steampowered.com"],
     "retentionDays":{"chat":7,"sessions":7,"events":7,"samples":30}}
```

Missing, unreadable or unknown content: programs and outside calls are off; screens and commands keep working. Retention accepts 0 (kind off) to 90.

## Helm values

| Value | Default | Meaning |
|---|---|---|
| `addons.enabled` | `true` | `false` removes the controller and the API routes |
| `addons.maxResources` | 256Mi program, 512Mi database, 10Gi storage | Upper limit per addon |
| `addons.database.image` | official `postgres`, by digest | |
| `addons.runtimeClassName` | empty | Stronger isolation such as gVisor where present |

New images `addon-gate` and `addon-runtime` join `image.digests`. The chart's DNS rule for the games namespace excludes addon programs and databases. Changing the default of any existing value is not needed.
