# Contract: CRD fields (spec 050)

## GameTemplate

```yaml
spec:
  customVersion:
    displayName: Custom version        # optional
    placeholder: "1.7.10"               # optional
    pattern: '^(1\.[0-9]{1,2}(\.[0-9]{1,2})?(-(pre|rc)-?[0-9]{1,2})?|[2-9][0-9]\.[0-9]{1,2}(\.[0-9]{1,2})?(-(snapshot|pre|rc)-?[0-9]{1,2})?|(1[1-9]|2[0-5])w[0-9]{2}[a-z])$'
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

OpenAPI shape and limits per `data-model.md`. No CEL on the template (cost budget, research R5), so a bounded last range passes admission; `gp-module validate` refuses it (module CI) and the operator treats the rule as invalid (servers using it fail with `template customVersion rule is invalid: …`). `gp-module validate` also checks pattern compile and portable syntax, bound order, loader uniqueness. Weekly snapshots exist only up to 2025, so `snapshotImages` needs no Java 25 entry; the pattern refuses weekly ids from 26 on.

## GameServer

```yaml
spec:
  customVersion:
    version: "1.7.10"
    loader: forge
```

CEL: `!(has(self.version) && self.version != '' && has(self.customVersion))`, message "choose a catalog version or a custom version, not both".

Operator condition on failure (same type/reason family as an unknown catalog id): message `custom version "1.7.10b": does not match the template's version pattern` / `loader "x" is not offered for custom versions` / `no image covers version "…"` / `template has no customVersion rule`.
