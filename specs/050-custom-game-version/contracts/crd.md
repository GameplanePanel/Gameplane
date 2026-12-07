# Contract: CRD fields (spec 050)

## GameTemplate

```yaml
spec:
  customVersion:
    displayName: Custom version        # optional
    pattern: '^(1\.[0-9]{1,2}(\.[0-9]{1,2})?(-(pre|rc)[0-9]{1,2})?|[2-9][0-9]\.[0-9]{1,2}(\.[0-9]{1,2})?(-(snapshot|pre|rc)-[0-9]{1,2})?|[0-9]{2}w[0-9]{2}[a-z])$'
    versionEnv: VERSION
    loaders:
      - { loader: vanilla, displayName: Vanilla, env: [{ name: TYPE, value: VANILLA }] }
      - { loader: forge,   displayName: Forge,   env: [{ name: TYPE, value: FORGE }] }
      # … paper, purpur, spigot, bukkit, fabric, quilt, neoforge
    images:
      - { below: "1.17",   image: "itzg/minecraft-server:java8-multiarch@sha256:…" }
      - { below: "1.20.5", image: "itzg/minecraft-server:java17@sha256:…" }
      - { below: "26",     image: "itzg/minecraft-server:java21@sha256:…" }
      - { image: "itzg/minecraft-server:java25@sha256:…" }
    snapshotImages:
      - { below: "21w19", image: "itzg/minecraft-server:java8-multiarch@sha256:…" }
      - { below: "24w14", image: "itzg/minecraft-server:java17@sha256:…" }
      - { image: "itzg/minecraft-server:java21@sha256:…" }
```

OpenAPI shape and limits per `data-model.md`. No CEL on the template (cost budget, research R5); `gp-module validate` and the operator check pattern compile, bound order, open last entry, loader uniqueness.

## GameServer

```yaml
spec:
  customVersion:
    version: "1.7.10"
    loader: forge
```

CEL: `!(has(self.version) && self.version != '' && has(self.customVersion))`, message "choose a catalog version or a custom version, not both".

Operator condition on failure (same type/reason family as an unknown catalog id): message `custom version "1.7.10b": does not match the template's version pattern` / `loader "x" is not offered for custom versions` / `no image covers version "…"` / `template has no customVersion rule`.
