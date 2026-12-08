# Data model: Custom game version (spec 050)

## GameTemplate.spec.customVersion (new, optional)

| Field | Type | Rules |
|---|---|---|
| `displayName` | string | optional, ≤64; label of the choice, default "Custom version" (localized in the dashboard) |
| `placeholder` | string | optional, ≤32; example shown in the empty version field (e.g. `1.7.10`); absent → no placeholder, the field hint names the accepted forms generically |
| `pattern` | string | required, ≤512; anchored, portable regex subset (research R5) the typed version must match |
| `versionEnv` | string | required, env var name (`^[A-Za-z_][A-Za-z0-9_]*$`, ≤128) that receives the typed version |
| `loaders[]` | list, 1..32, map key `loader` | `loader` (same pattern as `GameVersion.loader`), `displayName` (1..64), `env[]` (`corev1.EnvVar`, e.g. `TYPE=FORGE`) |
| `images[]` | list, 1..16 | `below` (optional release bound, e.g. `1.17`), `image` (required, pinned reference); last entry has no `below` |
| `snapshotImages[]` | list, 0..16 | same shape; bounds are weekly ids `YYwNN`; absent = weekly snapshots refused |

Validated by `gp-module validate` and the operator (no CEL, R5).

## GameServer.spec.customVersion (new, optional)

| Field | Type | Rules |
|---|---|---|
| `version` | string | required, `^[0-9a-z]([0-9a-z.-]*[0-9a-z])?$`, ≤32 |
| `loader` | string | required, `^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`, ≤40 |

CEL on `GameServer.spec`: `spec.version` (non-empty) and `spec.customVersion` are never both set. Unset → catalog behaviour exactly as today.

## Resolved entry (in memory, `GameVersion` with `Custom: true`)

| Field | Value |
|---|---|
| `ID` | `<version>+<loader>` (used in manifests; `+` is in neither charset, so it splits one way) |
| `DisplayName` | `<version> · <loader displayName>` |
| `Image` | first `images[]` (release) or `snapshotImages[]` (weekly) entry whose `below` is above the version, else the open entry |
| `Loader` | `loader` |
| `Env` | loader `env` + `{versionEnv: version}`; applied where catalog entry env is applied (after template env, before game config and `spec.env`) |
| `GameVersion` | `version` (registry filter token) |
| `Custom` | true (`json:"-"`) |

## Derived names

| Thing | Catalog | Custom |
|---|---|---|
| pod volume | `mods-<dnsSafe(id)>` | `cmods-<key>` |
| PVC | `<server>-mods-<dnsSafe(id)>` | `<server>-cmods-<key>` |
| manifest `gameVersion` | catalog id | `<version>+<loader>` |

`<key>` = `dnsSafe(<version>-<loader>)` + `-` + first 8 hex digits of SHA-256 of the ID (`gameversion.VolumeKey`).

Names longer than the DNS limits are truncated with the existing hash suffix (`truncateDNS`).

## State transitions

catalog ⇄ custom ⇄ other custom: each switch is one spec update; the operator re-renders the StatefulSet (image, env, mounted mod volume) and keeps every other mod PVC, so switching back restores that combo's mods (as catalog switches do today).
