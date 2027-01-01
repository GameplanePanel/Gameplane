# Contract: transition release, closing release, CA replacement

Words: **old authorities** are the agent CA and the DNS CA of an install made before this feature. The **transition release** is the first release that contains step 2 of the plan. The **closing release** is the first one that contains step 7.

## Starting points

| Install | What the transition release does |
|---|---|
| New install | Install CA only. No old authority, no old Secret, nothing to move (FR-022d) |
| Upgrade, generated agent CA | New `gameplane-ca`. The agent CA and the DNS CA become old authorities |
| Upgrade, agent CA supplied by the user (including every Argo CD install today) | The supplied CA is the install CA. Per-part certificates are issued from it. The supplied client certificate is the old client certificate. Only the DNS CA, if any, is an old authority |
| Remote cluster behind a gateway | Same as above, for that cluster alone. Order against the central panel does not matter (FR-026): the gateway link is not touched |

## Transition release: states of one game server

```mermaid
stateDiagram-v2
    [*] --> Legacy: upgrade
    Legacy --> Legacy: agent without caller check (pinned old image, or not restarted yet)
    Legacy --> Install: operator saw callerCheck in the agent's identity answer
    Install --> [*]
    [*] --> Install: server created after the upgrade
```

| State | Server certificate | Trusts | Accepts |
|---|---|---|---|
| Legacy | old agent CA | old agent CA | any certificate of the old agent CA, as before the upgrade |
| Install | install CA | install CA | roles of [allowed-callers.md](allowed-callers.md) |

The move replaces certificate, key and authorities in one Secret update. The agent reads them from one generation, so no handshake sees a mix. No restart is involved. A capture sidecar has a Secret of its own from the install CA (`<server>-capture-tls`) as soon as its Pod has that volume, and an archive worker always gets a certificate of the install CA. The agent of a release before this one is asked through `GET /v2/pods/{uid}/identity`; it checks callers when it answers the header `Gameplane-Caller-Check: true`.

A server that is stopped or asleep stays in Legacy and moves after its next start.

## Transition release: callers

API, operator, gateway and DNS hub:

- mount their new Secret and the old client certificate,
- trust the install CA and the old authorities when they verify a server,
- present the certificate whose issuer the server lists in its handshake; if the server lists both, the new one.

Web, SFTP endpoint, bridge, telemetry receiver and Prometheus use the install CA only.

## Transition release: status (FR-022b)

ConfigMap `gameplane-pki-status`, written by the issuer, has `installCAFingerprint` (SHA-256 of the install CA), `installCANotAfter`, `certificates` (Secret name, role and end of each), `problem` and `observedAt`.

ConfigMap `gameplane-pki-legacy`, written by the operator, which knows the game servers:

| Key | Content |
|---|---|
| `phase` | `install-only` or `transition`; `unknown` when the state could not be read, which nothing may take for finished |
| `legacyAuthorities` | fingerprint of the old agent CA, empty when none. The old DNS CA is not listed: no part uses it after the add-on is upgraded |
| `legacyDependents`, `legacyDependentsTotal` | `namespace/server/role` still on an old authority, one per line, capped at 200 entries, and the total |

The same count is the metric `gameplane_pki_legacy_dependents` and a panel in the shipped dashboard.

## Rollback (FR-025)

A rollback from the transition release to the release before it works: the old Secrets were never changed, and a server in state Install is given a Legacy Secret again by the older operator, which issues from the agent CA as it always did when the fingerprint on a Secret does not match. The upgrade test rolls back and checks this.

A rollback from the closing release past the transition release is not supported.

## Closing release

Preflight Job `gameplane-pki-preflight`, before anything changes:

| Finding | Result |
|---|---|
| `gameplane-pki-legacy` missing, or `phase` is `unknown`, and an old authority Secret present | Fail: "upgrade to <transition release> first" |
| `legacyDependents` not empty | Fail, listing them and the step: restart the server, or remove the pinned agent image |
| `phase` of `gameplane-pki-status` is `rotating` or `unknown`, or `ca.crt` of a supplied CA holds more than one certificate | Fail: finish the CA replacement first. A supplied CA has no `phase` of its own, its owner takes the steps |
| none of the above | Pass |

Then the chart removes the old Secrets, the old Service port entries and the old values. The operator issues from the install CA for every server, including those that were stopped during the whole transition (FR-023), and receivers no longer contain the code path for an old authority.

## CA replacement on a running install (FR-030)

The admin starts it with one documented command that sets the annotation `gameplane.local/replace-ca=start` on `gameplane-ca`. The annotation then holds the step.

| Step | What the issuer does | Wait before the next step |
|---|---|---|
| `trust-both` | Adds a new CA to `ca.crt` of `gameplane-ca` and keeps its key as `next.key`. Every certificate is written again from the old CA with both CAs as trust | Until every certificate follows, those of game servers included, then 5 minutes for the files to reach the Pods |
| `reissue` | Makes the new key `ca.key`, which drops the old key. Every certificate is issued from the new CA | same |
| `finish` | Removes the old CA from `ca.crt`, and so from every Secret | Until every certificate follows, those of game servers included |
| none | Removes the annotation. Only now `phase` is `current` again | none |

`phase` of `gameplane-pki-status` is `rotating` throughout and `replacementStep` names the step. While the CA cannot be read it keeps the last known value, or is `unknown` when there is none; with the status unreadable too, nothing is written. The bundle is written before the status, so in the step that the status names it holds the CAs of that step. When the bundle cannot be written, the status keeps the step before. A CA that has already ended goes from the start straight to `reissue`, because nothing can follow it any more. No Pod restarts. Stopping in any step leaves a working install, and the command can be run again.

The issuer has no rights in the namespaces of game servers. The operator writes into the ConfigMap `gameplane-pki-servers` which generation of the CA all servers follow, and wakes the reconcile of those that do not. The issuer goes on without this ConfigMap only when the part lists name no operator. A server whose configuration is refused still gets its certificates.

A supplied CA is never written, so that its source in Git stays right. Its owner takes the same steps in the Secret and waits for `settled: "true"` in `gameplane-pki-status` between them. This replaces the key `next` of the first plan.

Replacing one part's certificate (FR-030, FR-031): delete its Secret. The issuer restores it with a new key within seconds. The old certificate stays valid until it expires, at most 90 days; an admin who needs it refused at once replaces the CA.
