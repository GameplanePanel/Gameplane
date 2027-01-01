# Data model: Encrypt every internal connection

No database table and no CRD changes. Everything is Kubernetes objects in the release namespace, plus per-server Secrets in the game namespaces.

## Objects

| Object | Kind | Owner | Lifetime |
|---|---|---|---|
| `gameplane-ca` | Secret | issuer (or the user, when supplied) | the install; kept on uninstall |
| `gameplane-ca-bundle` | ConfigMap | issuer | the install |
| `gameplane-<part>-tls` | Secret, one per control-plane part | issuer | while the part is enabled |
| `gameplane-pki-monitoring` | Secret | issuer | while `serviceMonitors.enabled` |
| `<server>-agent-tls`, `<server>-tunnel-tls`, capture and worker Secrets | Secret | operator, owned by the GameServer or its Job | the server or the Job |
| `gameplane-pki-parts`, `gameplane-pki-parts-<add-on>` | ConfigMap | main chart, each add-on chart | the release that wrote it |
| `gameplane-pki-status` | ConfigMap | issuer | the install |
| `gameplane-pki-legacy` | ConfigMap | operator | the install, until the closing release |
| `gameplane-agent-ca`, `gameplane-agent-client`, `gameplane-dns-ca`, old DNS Secrets | Secret | chart, unchanged | upgraded installs only, until the closing release |

Fields, names and annotations of the Secrets: [contracts/identities.md](contracts/identities.md). Status keys: [contracts/transition.md](contracts/transition.md).

## Part list entry

| Field | Type | Rule |
|---|---|---|
| `role` | string | one of the roles in identities.md |
| `secretName` | string | unique in the list |
| `dnsNames` | list | required when `serves` is true |
| `serves`, `calls` | bool | at least one is true |

The issuer deletes a managed Secret whose role is no longer in the list.

## Rules

- One URI per certificate; the role in it equals the `role` of its list entry or per-server kind.
- A Secret's `ca.crt` never contains an authority that `gameplane-pki-status` or `gameplane-pki-legacy` does not list.
- A per-server Secret is `legacy` or `install`, never a mix (one update moves it).
- One issuer writes at a time: the Deployment has one replica and replaces it with `Recreate`. The store refuses a write to a Secret that changed since it was read.
- `ca.key` is mounted by no Pod; the issuer reads it through the Kubernetes API.

## States

Install as a whole: `install-only` ⇄ `rotating`, and for upgraded installs `transition` → `install-only` at the closing release. Per server: `Legacy` → `Install` ([transition.md](contracts/transition.md)).

## Docker Compose

The same model as files on the `panel-pki` volume: `ca/ca.crt`, `ca/ca.key`, `web/{tls.crt,tls.key,ca.crt}`, `api/{tls.crt,tls.key,ca.crt}`. Only the `pki` service mounts `ca/`.
