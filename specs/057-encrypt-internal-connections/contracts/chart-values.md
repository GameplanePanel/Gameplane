# Contract: chart values

No value is needed for a default install or upgrade (SC-004).

## Added

| Value | Default | Meaning |
|---|---|---|
| `pki.caSecretRef.name` | `""` | A Secret with `ca.crt` and `ca.key` to use as the install CA. Empty: the issuer creates `gameplane-ca` |
| `pki.certificateLifetime` | `2160h` | Lifetime of part and per-server certificates. Minimum `1h`, used by the renewal tests. A shorter value also replaces the certificates that are valid for longer |
| `pki.renewBefore` | `720h` | Time left at which a certificate is renewed. At least `10m`, the time a new one needs to reach every Pod, and at most half the lifetime |
| `pki.resources`, `pki.nodeSelector`, `pki.tolerations`, `pki.affinity`, `pki.topologySpreadConstraints`, `pki.priorityClassName` | small, empty | Resources and placement of the Pod `gameplane-pki` |
| `serviceMonitors.tlsSecret`, in `gameplane-monitoring` (spec 058) | `gameplane-pki-monitoring` | The Secret the chart's `ServiceMonitor` objects present. Read-only name, documented for people who write their own |

There is no value that turns mTLS off, keeps a plain port, or skips a caller check (FR-003).

## Changed

| Value | Change |
|---|---|
| `api.agentMTLS.caSecretRef.name` | Alias of `pki.caSecretRef.name`. A non-default name keeps working and makes that CA the install CA. Setting both to different names fails the render |
| `api.agentMTLS.clientCertRef.name` | Read only in the transition release, as the old client certificate. Removed in the closing release |
| `gateway.agentClientSecret`, `gateway.agentCASecret` | Read only in the transition release. The gateway's own certificate replaces them |
| `ingress.annotations` | The chart adds `nginx.ingress.kubernetes.io/backend-protocol: "HTTPS"` to its three Ingress objects. A user value for the same key wins |
| `argoCD.enabled` | No longer requires external CA and client Secrets. The add-on `gameplane-dns` (spec 058) no longer needs certificates of your own there |
| `apiURL`, in `gameplane-sftp` (spec 058) | Unchanged for a remote panel. Empty still means the API of the same cluster, now over mTLS |

## Removed in the closing release

`api.agentMTLS.clientCertRef`, `gateway.agentClientSecret`, `gateway.agentCASecret`, the old Service port entries, and the templates that render `gameplane-agent-ca`, `gameplane-agent-client`, `gameplane-dns-ca` and the old DNS Secrets. Helm deletes those Secrets when their templates disappear, which removes the old private keys.

A Secret the user created themselves (supplied CA, supplied client certificate) is never deleted by the chart. The upgrade notes say to delete a supplied client certificate by hand.

## Objects the chart writes for the issuer

| Object | Content |
|---|---|
| ConfigMaps with the label `gameplane.local/pki-parts: "true"` | `gameplane-pki-parts` from the main chart and `gameplane-pki-parts-<add-on>` from each add-on chart with a part (spec 058). Key `parts.json`: one entry per part with role, provider of a DNS manager, DNS names, and whether it serves, calls, or both. While a list is missing or broken, no certificate is removed |
| Role and RoleBinding `gameplane-pki` | For the issuer: read `gameplane-ca`; create Secrets; read, update and delete only the fixed Secret names the issuer can derive; list ConfigMaps; write `gameplane-pki-status` and `gameplane-ca-bundle` |
| Deployment `gameplane-pki` | The issuer, in every install |
| Job `gameplane-pki-preflight` | Closing release only; `pre-upgrade` hook and Argo CD `PreSync` |

## Render rules

| Case | Result |
|---|---|
| Render without cluster access | Same output every time: no certificate or key is in any template |
| `pki.caSecretRef.name` names a Secret that is missing or lacks a key | The issuer reports it in its status and logs and issues nothing; Pods wait. A render against a live cluster fails with the Secret's name |
| A lifetime that is not a whole number of hours, minutes or seconds | Render fails |
| `pki.renewBefore` below `10m` or larger than half of `pki.certificateLifetime` | Render fails |
