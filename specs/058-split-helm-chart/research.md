# Research: Split the Helm chart (spec 058)

Read on master `4d4ef80` (v0.6.4). Nothing was run on a cluster; [R12](#r12-measured-and-not-measured-yet) lists what was measured since, and what is still open. Helm was not available in the planning container, so sizes come from `tar` and `gzip` on the same files Helm packages.

## R1: How the panel learns that an add-on is installed (FR-007, FR-008)

**Found.** Today the main chart wires features in at render time:

| Feature | Wiring in the main chart | Where |
|---|---|---|
| Audit syslog bridge | `--audit-webhook-url=http://gameplane-audit-syslog-bridge...` and `GAMEPLANE_AUDIT_WEBHOOK_BUNDLED` on the API | `templates/api.yaml:375`, `:530` |
| Telemetry receiver | `--telemetry-endpoint=http://gameplane-telemetry-receiver...` and `GAMEPLANE_TELEMETRY_BUNDLED` on the API | `templates/api.yaml:392`, `:534` |
| SFTP | `GAMEPLANE_SFTP_ENABLED`, `_PORT`, `_PUBLIC_ADDRESS`, `_HOST_KEY_SECRET`, `_LOCAL_SERVICE_TOKEN` on the API, plus a Role to read the host key Secret | `templates/api.yaml:166`, `:481` |
| DNS | `--dns-enabled` on the operator | `templates/operator.yaml:494` |
| Node diagnostics | `--diagnostics-namespace`, `--diagnostics-storage-class` on the operator | `templates/operator.yaml:510` |
| MCP server | none; it only reads | `templates/mcp-server.yaml` |
| Monitoring | none in the API or operator; network rules for the scraper in `templates/networkpolicies.yaml:263` | |

All of it is read once at process start (`api/cmd/main.go:339`, `:514`, `:824`, `:860`; `operator/cmd/main.go:254`).

**Decision.** Each add-on chart creates one ConfigMap in the control-plane namespace, `gameplane-addon-<name>`, the **presence record** ([contract](contracts/addon-presence.md)). The main chart mounts the records into the API and the operator as optional ConfigMap volumes; both look at the mounted files every 30 seconds and apply changes without a restart (changed on 2026-12-25 from reading by name through the Kubernetes API, see R12). The flags and environment variables above are removed.

**Rationale.** It is a Kubernetes primitive, it needs no setting in the main install, it disappears with `helm uninstall`, and it works the same under Argo CD and Flux. Mounted volumes need no permission on ConfigMaps at all, and they work for a standalone panel, whose API has no access to Kubernetes.

**Alternatives considered.**

- A switch that stays in the main chart: rejected, it is the flag the request removes.
- The add-on restarts the API with new flags: it needs a permission to patch the API Deployment, and it makes Argo CD see drift.
- Detecting the add-on by its Service or Deployment: the API would need to know each add-on's object names and could not learn its settings (public address, port).
- A new CRD: more bytes in the main chart for a record that never needs a reconciler.

**Cost.** The API's audit webhook target, telemetry endpoint and SFTP settings, and the operator's DNS and node diagnostics switches, become values that can change while the process runs. That is Go work in `api/cmd`, `api/internal/audit`, `api/internal/telemetry`, `api/internal/handlers` and `operator/cmd`, `operator/internal/controller`.

## R2: How an add-on learns about the main install (FR-009, FR-011, FR-025)

**Found.** An add-on needs facts only the main install has: the control-plane and games namespaces, whether network rules are on, the image registry and digests, whether the panel is standalone, whether the API runs in this cluster, the pod security version. A NetworkPolicy that selects the API Pods would isolate them if the main install runs without network rules, so the add-on cannot guess.

**Decision.** The main chart publishes one ConfigMap, `gameplane-install`, the **install record** ([contract](contracts/addon-presence.md#the-install-record)). Add-on charts read it with `lookup` at install and upgrade. An offline render (`helm template`, Argo CD) cannot read it, so every fact has a matching value under `main.*` in the add-on chart, and the render stops with the missing names when neither is available, as the main chart does today for `dns.clusterID`.

**Alternatives considered.** Repeating the facts in every add-on's values for everyone: more to type and easy to get wrong. A shared values file: Helm has no native way to share one across releases.

## R3: What Helm does to a feature's objects when its files leave the chart (FR-016, FR-017)

**Found.** On upgrade Helm deletes every object of the previous revision that the new chart does not render, unless the **live** object carries `helm.sh/resource-policy: keep`. The main chart already relies on the live annotation (`templates/api.yaml:4`). Kept today: the SFTP host key and service token Secrets (`sftp.yaml:53`, `:70`), the bridge token (`audit-syslog-bridge.yaml:22`), the DNS namespaces and identity ConfigMap (`dns.yaml:44`, `:56`). Not kept: the telemetry receiver's volume (`telemetry-receiver.yaml:56`), every Service (the SFTP and DNS zone Services can be LoadBalancers whose address would change), the DNS CA and certificate Secrets, the node diagnostics namespace.

**Decision.** The main chart of the split release runs a **hand-over step** as a pre-upgrade hook, before Helm deletes anything. It marks the objects of the [hand-over list](contracts/handover.md) as kept. Deployments, ServiceAccounts, roles and network rules are not on the list: Helm deletes them and the add-on creates them again.

**Rationale.** It is automatic (FR-017), it runs before the deletion, and it needs no earlier release to prepare anything.

**Alternatives considered.** Adding the annotation in the release before the split: it works only for people who pass through that release with the right chart, and Services cannot carry a permanent keep without changing uninstall today. A manual `kubectl annotate` step in the guide: easy to forget, which FR-017 rules out.

## R4: How an add-on takes over existing objects (FR-018)

**Found.** Helm refuses to install a chart when an object it renders exists and belongs to another release ("invalid ownership metadata"). It adopts the object when `meta.helm.sh/release-name`, `meta.helm.sh/release-namespace` and the label `app.kubernetes.io/managed-by: Helm` already name the installing release. `--take-ownership` skips the check but needs Helm 3.17; the project supports 3.13 (`docs/compatibility.md:22`). The check runs before pre-install hooks, so the add-on chart cannot fix ownership itself.

**Decision.** The hand-over step also rewrites the ownership of every object on the hand-over list to the add-on's release. That requires the release name to be known in advance, so each add-on has one fixed release name, equal to its chart name (`gameplane-dns`, `gameplane-sftp`, ...), installed in the control-plane namespace. The add-on chart stops with a message for any other name or namespace. This also answers the edge case "installed twice".

**Alternatives considered.** Free release names with `--take-ownership`: needs Helm 3.17 and is not available through Flux for certain. Renaming every object in the add-on so nothing collides: the SFTP host key and the DNS identity would be created anew, which is the data loss FR-016 forbids.

## R5: How the upgrade refuses (FR-014, FR-015, OD-4)

**Found.** A removed setting is still readable by templates when the admin passes it or when `--reuse-values` brings it from the stored release. After the split, `--reuse-values` brings `dns.enabled: false` and the like for every panel; only `true` matters.

**Decision.** `templates/validate.yaml` keeps one check: if any [old setting](contracts/chart-values.md#old-settings-that-stop-the-upgrade) is true, the render fails with one message that lists each feature in use, its add-on command and the upgrade guide's address. A render failure happens before hooks and before any change, on Helm, Flux and Argo CD alike, and offline too.

Because the render fails while old settings are on, the hand-over step only ever runs on an upgrade whose values no longer ask for the features. It finds the objects by their fixed names, not by settings.

## R6: Shared chart code

**Found.** Seven add-on charts need the same helpers: labels, image reference with registry and digest overrides (`_helpers.tpl:103` and following), the preflight of R2, the presence record, the restricted security context. Copying them seven times would trip the duplicate-code check (blocks of 20 lines).

**Decision.** A Helm library chart, `charts/gameplane-lib`, vendored into each add-on at package time (`helm dependency build` with a `file://` reference). It is not published on its own. The main chart does not use it, so the main package does not grow.

## R7: Where each file goes

| Today, in `charts/gameplane/` | After |
|---|---|
| `templates/dns.yaml`, `dns-tls.yaml`, `validate-dns.yaml`, `_dns.tpl`, the `dns` group of `platform-rules.yaml` | `charts/gameplane-dns/` |
| `templates/sftp.yaml`, the `sftp` group of `platform-rules.yaml`, the SFTP parts of `servicemonitors.yaml`, `tests/sftp.sh` | `charts/gameplane-sftp/` |
| `templates/mcp-server.yaml`, `tests/mcp-server-rbac.sh` | `charts/gameplane-mcp-server/` |
| `templates/audit-syslog-bridge.yaml` | `charts/gameplane-audit-syslog-bridge/` |
| `templates/telemetry-receiver.yaml`, its ServiceMonitor | `charts/gameplane-telemetry-receiver/` |
| `dashboards/`, `templates/grafana-dashboard.yaml`, `servicemonitors.yaml`, `prometheusrule.yaml`, `monitoring-rules.yaml`, `platform-rules.yaml`, `monitoring-validation.yaml`, the scraper rules of `networkpolicies.yaml`, the monitoring tests | `charts/gameplane-monitoring/` |
| `templates/diagnostics.yaml` | `charts/gameplane-node-diagnostics/` |
| The matching blocks of `values.yaml` and `values.schema.json` | the add-on's own files |

The API's Role for the SFTP host key (`api.yaml:166`) stays in the main chart and gains the service token Secret, both by fixed name, so the API can read them when the add-on arrives later.

Alert rules and scraping for an add-on's own parts live in that add-on (`serviceMonitor.enabled`, `prometheusRule.enabled`), because the monitoring add-on cannot know which add-ons exist at render time. Dashboards stay together in the monitoring add-on; a panel for an absent add-on shows no data, as today with the feature off.

## R8: Size after the split (SC-001, FR-022, FR-023)

| | Bytes, packaged |
|---|---|
| Main chart today | about 187,400 |
| With spec 055 (its own estimate) | about 193,000 |
| Files of the seven add-ons leave | about -35,000 |
| Their settings and comments leave `values.yaml` | about -4,000 |
| Install record, hand-over step, refusal, API role | about +3,000 |
| Main chart of the split release | about 157,000 |
| Embed limit | 196,608 |
| Margin | about 39,000 (SC-001 asks for 30,000) |

**Measured** on 2026-12-26 with Helm 4.3.1, on the spec 039 branch with spec 055's first three parts merged (177,680 bytes before the split):

| Chart | Bytes, packaged |
|---|---|
| gameplane | 138,948 |
| gameplane-monitoring | 27,709 |
| gameplane-dns | 17,912 |
| gameplane-sftp | 12,102 |
| gameplane-telemetry-receiver | 11,761 |
| gameplane-audit-syslog-bridge | 9,421 |
| gameplane-mcp-server | 8,790 |
| gameplane-node-diagnostics | 8,616 |

The main chart is 57,660 bytes under the embed limit.

**Decision.** A script, `hack/check-chart-size.sh`, packages every chart and fails when the main chart is over **166,608 bytes** (the limit minus 30,000) or any add-on is over 196,608. It prints every size. It runs in CI's chart job and in `make lint`. (Changed on 2026-12-30: CI only reports, the release fails; see [the contract](contracts/size-budget.md).) The largest add-on, monitoring, is about 25,000 bytes.

## R9: Versions and publishing (FR-024 to FR-026)

**Found.** `release.yaml:257` packages `charts/gameplane` and the CRD chart and pushes each to `oci://ghcr.io/gameplanepanel/charts`, with digests, signatures and attestations per chart. Chart versions are set from the tag.

**Decision.** The same loop runs over every chart folder except the library. Each add-on's `Chart.yaml` carries the same `version` and `appVersion` as the main chart; `hack/check-doc-versions` gains the add-on charts. The presence record carries the add-on's version. The API compares it with its own and reports "behind" or "ahead"; the main chart's install notes list add-ons whose record shows another version (read with `lookup`, so not on offline renders); the add-on's preflight refuses to install against a main install of another minor version.

## R10: The dashboard (FR-008)

**Found.** Admin Settings has sections per subject; the SFTP and DNS screens already show "not enabled" states driven by the API.

**Decision.** One new section, Admin Settings, Add-ons: a row per known add-on with installed or not, version, and "behind" when versions differ, plus the install command for the ones not installed. It is designed in `design.fig` first (rule 1). One API route, `GET /api/v1/admin/addons`, admin only. Existing "not enabled" texts that name an old setting change to name the add-on.

## R11: Order with specs 039, 055 and 057

- **039** (#1237): this feature is built after it merges. Never edited from here.
- **055**: its database stays in the main chart (OD-2). Its stack is independent.
- **057**: it rewrites certificate handling in most of the same templates and adds its own transition between two releases. Whichever of 057 and 058 is built second is written against the first. 058 is built first (OD-5, settled by the maintainer on 2026-12-24): it is a move of today's simple state, it frees the room 055 and 057 need, and the hand-over list is shortest now. 057's tasks are then updated to name add-on chart paths for the DNS, SFTP, bridge and telemetry parts.
- **Releases**: OD-4 allows no release in which a feature exists in both forms or in which only some features moved. The pull requests of this feature are therefore stacked and merged together between two releases.

## R12: Measured, and not measured yet

Items 1 to 4 were measured on 2026-12-25 on a kind cluster (Kubernetes 1.34.0) with Helm 3.13.3 and Helm 4.3.1, the pinned version, using throwaway sample charts.

1. **Packaged sizes.** The main chart on the build's base (spec 039 with master merged in) is 178,777 bytes with Helm 4.3.1. Helm 4 packages the same chart about 5,200 bytes larger than Helm 3.13 (180,911 against 175,700 on the spec 039 head), so `hack/check-chart-size.sh` must run with the pinned Helm 4. Add-on sizes follow as each chart is written.
2. **Live keep mark: works.** A pre-upgrade hook that sets `helm.sh/resource-policy: keep` on the live objects stops their deletion in the same upgrade, on both Helm versions. An object without the mark was deleted, as expected.
3. **Adoption: works.** After the hook rewrote `meta.helm.sh/release-name`, `helm install` of the add-on adopted the Secret, ConfigMap, PersistentVolumeClaim, Service and Namespace with the same UIDs, without `--take-ownership`. A release with another name is refused, so the fixed release name is needed.
4. **Service address: kept.** The Service is the same object throughout (same UID, cluster IP and node port). kind has no load balancer, so the external address itself was not observed; it belongs to the object, which never goes away.

What the measurements added:

- **Adoption applies the add-on's manifest.** A Secret value written in the add-on's template replaced the old one. Every add-on chart must read existing values with `lookup` before it writes a generated secret, as the main chart does today.
- **Uninstall reads keep from the release.** `helm uninstall` of the add-on deleted the adopted objects although the live keep mark was still there, on both Helm versions. An add-on chart must carry the keep annotation in its own template for everything that has to outlive an uninstall (rule 9 of [charts.md](contracts/charts.md)).
- **A standalone panel's API has no Kubernetes access** (`automountServiceAccountToken: false`, no client). The first plan had the API read presence records by name; the records are mounted as optional volumes instead ([addon-presence.md](contracts/addon-presence.md)).
- The hook is safe to repeat: a second main upgrade after the add-on install changed nothing.

Measured on 2026-12-26 (T003):

5. Argo CD: **measured, and the first plan was wrong** (2026-12-26, Argo CD 3.6.1 on the same cluster, sample charts, automated sync with pruning and self-heal). Argo CD renders with `helm template`: `lookup` finds nothing and the render is never an upgrade, so the pre-upgrade hook does not exist there. Without a guard, the sync that removed the feature **deleted** the Secret, the volume claim, the Service and the namespace.
   - With `argocd.argoproj.io/sync-options: Prune=false` on the live objects, they stayed, and the add-on's Application took them over with the same UIDs.
   - A PreSync hook that sets the mark works within the same sync: the objects were kept in 7 of 7 runs.
   - With the sync option `FailOnSharedResource=true` the add-on's Application refuses an object that still carries the main Application's `argocd.argoproj.io/tracking-id` ("Shared resource found"). Without that mark the main Application no longer lists the object at all.
   - A generated value is written anew by the add-on's Application, because `lookup` finds nothing: the Secret changed from the old to the new value. Secrets must be named by the administrator there, as `docs/argocd.md` already asks for SFTP.
   - So the main chart has a second form of the step, `templates/handover-argocd.yaml`, for `argoCD.enabled`.
6. Flux (helm-controller 1.7.1): **works as planned**. The hook ran, one HelmRelease per add-on adopted the objects with the same UIDs, and `lookup` kept the Secret's value.

7. The time of a move (SC-004), **measured in CI** on 2026-12-26 by `TestAddon_UpgradeSplit_Everything` (kind, amd64, images already loaded): the main upgrade and the install of all seven add-ons took 1 minute 21 seconds together. The time a person needs to read the guide and gather the settings comes on top; the walk by hand (T109) measures that.
8. The way back, **measured** on 2026-12-26 with sample charts. After `helm uninstall` of the add-on and giving the kept objects back, `helm rollback` of the main release works with Helm 4.3.1 and **fails with Helm 3.13.3** (`no Secret with the name "..." found`): Helm 3 refuses a rollback over an object the current release does not have. `helm upgrade` to the older chart version works on both and keeps the same objects and values. The guide uses the upgrade. Services and DNS certificates go with the add-on and are created anew.

## R13: Installing from the panel (User Story 6, FR-030 to FR-039)

**Found.** Add-on charts create namespaces, cluster roles and Secrets, and Kubernetes lets nobody hand out a right they do not hold, so whoever installs them is close to cluster admin. The API holds nothing of the kind today. A Job started by the API would need an account with those rights, and the right to create Pods in that namespace is the right to use the account.

**Decision.** A separate part, `gameplane-addon-installer`, runs all the time while the setting is on and polls a ConfigMap for requests ([panel-install.md](contracts/panel-install.md)). The API can write that ConfigMap and nothing else. The charts are in the installer's image, so a request cannot name a chart, a version or an address, and an install needs no internet access beyond the images.

**Helm itself, not its library.** The image runs the Helm 4 command the documentation uses. That keeps the Helm library, with its large dependency tree, out of the operator module, and shows Helm's own words when a run fails.

**Upgrade with `--reset-then-reuse-values`.** `--reuse-values` keeps the old chart's defaults, so a setting that is new in this version would be missing (FR-037).

**Not chosen.** The Helm library in the operator (its account would need the rights on every install, also with the setting off); the API running Helm (FR-035); fetching charts from the registry (a second address to trust and a failure without internet access).

**Measured** on 2026-12-26 on a kind cluster, with the real API, installer and dashboard: installing DNS and upgrading SFTP by one version took about 20 seconds each and kept the values; a chart whose Pod never got ready ended as failed with Helm's reason, and could be started again. Releases made by Helm 4 can be upgraded and removed with Helm 3.13.3, and the other way round.
