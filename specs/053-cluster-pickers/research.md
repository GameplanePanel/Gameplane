# Research: Cluster pickers with live data

Read against `master` at `3a8c674`; R11 lists what changed when the build started on `391a914cb`. Nothing here was run; code facts come from reading, upstream facts from the linked sources.

## R1. How the panel knows which address manager a cluster runs

**Decision**: the chart writes one ConfigMap, `gameplane-address-manager`, in each cluster's operator control-plane namespace, with keys `manager` (`none`, `metallb`, `cilium`) and `metalLBNamespace`. The API reads it (`get` on that one name) for the selected cluster. A missing or unreadable ConfigMap means "unknown", and the field falls back to typing.

**Rationale**: `operator.addressManager` and `operator.metalLBNamespace` are Helm values passed only to the operator. The API cannot know them, least of all for a remote cluster. Listing whatever pools exist without knowing the manager would offer names Gameplane ignores, for example MetalLB pools on an install left at the default `none`. The namespace lookup already exists for the root-override switch (`securitySettingsNamespace` in `api/internal/handlers/security_settings.go`) and covers home and remote clusters.

**Alternatives considered**: environment variables on the API (home cluster only); extra keys in `gameplane-security-settings` (the API can write that object, and it holds a security switch); guessing from installed CRDs (wrong when a cluster runs Cilium for networking and MetalLB for addresses).

## R2. Reading MetalLB pools

**Decision**: list `metallb.io/v1beta1` `ipaddresspools` in `metalLBNamespace`. The entry name is the object name; the hint is `spec.addresses` joined.

**Rationale**: that is the version, the namespace and the name the operator itself checks (`checkMetalLBPoolExists`), so a listed pool is one the operator will find. The [MetalLB API reference](https://metallb.io/apis/) documents `v1beta1`.

**Limits kept**: a pool with `autoAssign: false` is listed, because naming it is how it gets used. A pool that `serviceAllocation` restricts to other namespaces is listed too; the server then reports the refusal as it does today for a typed name.

## R3. Reading Cilium pools

**Decision**: list `ciliumloadbalancerippools`, trying `cilium.io/v2` first and `cilium.io/v2alpha1` when the first is not served. The offered names are the values the pool's `spec.serviceSelector` accepts for the label `gameplane.local/lb-pool`: its `matchLabels` value and the values of a `matchExpressions` entry with operator `In`. Pools without that label, and pools with `spec.disabled: true`, are left out. Two pools with the same value become one entry with both ranges in the hint. Values that the GameServer field would refuse are dropped.

**Rationale**: Gameplane writes the preference as that label on the Service, so the value is what matches, not the object name. The CRD files in the Cilium repository show `v2alpha1` only up to 1.17, both versions in 1.18 with `v2` stored, and `v2alpha1` deprecated in 1.19 ([1.17](https://github.com/cilium/cilium/blob/v1.17.0/pkg/k8s/apis/cilium.io/client/crds/v2alpha1/ciliumloadbalancerippools.yaml), [1.18](https://github.com/cilium/cilium/blob/v1.18.0/pkg/k8s/apis/cilium.io/client/crds/v2/ciliumloadbalancerippools.yaml), [1.19](https://github.com/cilium/cilium/blob/v1.19.0/pkg/k8s/apis/cilium.io/client/crds/v2/ciliumloadbalancerippools.yaml)). The kind is cluster-scoped. A [disabled pool](https://docs.cilium.io/en/stable/network/lb-ipam/) hands out no new address.

**Side effect**: the example in `docs/networking.md` still uses `v2alpha1`; it is updated in the same PR.

## R4. Which Secrets and keys a server form offers

**Decision**: one read, `GET /server-secrets?server=<name>`, returns the Secrets that `isServerOwnedSecretObject` accepts for that live server, each with its sorted key names. The save check and the list use the same function. Secrets are listed in pages of 100, and values are dropped page by page inside the handler.

**Rationale**: the panel accepts a reference only when an owner reference names the live GameServer, so any other filter would offer names that fail on save (SC-007). Returning the keys with the names fills both dropdowns with one request.

**Why not `/servers/{name}:secrets`**: on `/servers/{name}...` paths the permission check also lets the server's owner and collaborators through without `servers:write`. They cannot save the form (`PUT /servers/{name}` refuses them), so FR-013 says they must not get the names. A path outside `/servers` has no such fallback.

**Alternatives considered**: a metadata-only list followed by one `get` per owned Secret avoids loading other Secrets' values into the API's memory, but needs a second Kubernetes client on every registration. The API already holds `list` on Secrets in these namespaces. Not worth it.

**Wizard**: a server being created has no owned Secret, so field 3 makes no request and shows the empty state. See Assumptions in the spec for the related existing problem.

## R5. Namespaces for role grants and the default namespace

**Decision**: `GET /managed-namespaces` returns `scope.AllowedNamespaces`, for callers with `users:manage` or `config:manage`.

**Rationale**: `addBinding` accepts exactly that list (`scope.Allowed`) for every cluster, plus `*` for some remote roles. `GET /namespaces` is not usable: it returns only the namespaces where the caller can read servers. The list is the panel's own configuration, so no cluster read can fail or be slow.

**Consequence**: the list is the same for every cluster, because Gameplane has one allow-list. The panel does not check that a remote cluster really has the namespace; it does not today either.

## R6. Failure and slowness

**Decision**: a cluster read has 4 seconds in the API and the browser stops waiting after 5. Any failure (forbidden, kind not served, timeout, unreachable) answers 200 with `available: false` and no items; the cause is logged and not returned. An answer that arrives after the browser gave up is ignored until Retry or the next open. This is the convention spec 052 uses for `GET /storage-classes`.

**Rationale**: these lists help fill in a form. A failed one is a normal state on older or restricted clusters, not an error of the form.

A list stops after 1000 entries and sets `partial: true`.

## R7. One shared dropdown

**Decision**: `web/src/components/ui/ClusterPicker.tsx`, plus a small query hook `web/src/lib/useClusterChoices.ts`. All seven fields use it, and so does the storage field of spec 052. Whichever spec is built first creates it.

**Rationale**: FR-008 asks for identical behaviour. The pieces exist in HeroUI v3, and `GlobalSearch.tsx` already uses its search field. No new dependency.

**Reading again on open** (FR-002): `staleTime: 0` and a refetch on mount, so a newly created pool shows the next time the form opens. Cached names stay visible during the refresh.

## R8. Permissions

| Where | Added | When |
|---|---|---|
| Home, ClusterRole `<release>-api-read` | `get`, `list` on `metallb.io/ipaddresspools` | `operator.addressManager: metallb` |
| Home, same role | `get`, `list` on `cilium.io/ciliumloadbalancerippools` | `operator.addressManager: cilium` |
| Home, control-plane namespace | `get` on ConfigMap `gameplane-address-manager` | always with API and operator |
| Remote | the same three, bound by the admin to the registered identity | optional, documented in `docs/gateway-install.md` |

MetalLB pools are granted cluster-wide and not through a Role in `metallb-system`: the chart allows choosing `metallb` before MetalLB is installed, and a Role in a missing namespace would fail the install. Secrets need nothing new: the API already lists them in games namespaces when `gameSecretManagement` is on, and without it the picker falls back to typing.

## R9. Existing tests this changes

These tests type into a box that becomes a dropdown. None is removed; each keeps its assertion and only the way it enters the value changes. The exact before/after goes to the maintainer for sign-off before the dashboard step, as the repository requires.

| File | Lines | Touches |
|---|---|---|
| `CreateServer.test.tsx` | 696, 738, 754 | address pool |
| `CreateServer_tunnel.test.tsx` | 408, 596 | existing Secret |
| `Networking.test.tsx` | 164, 218, 244, 303, 572 | address pool |
| `EnvVars.test.tsx` | 84, 95-104 | Secret name and key |
| `Users.test.tsx` | 923, 942, 959, 1006-1007, 1025-1026 | grant namespace, All namespaces button |

`AdminSettings` and `ClusterConfiguration` tests carry `defaultNamespace` only in mock data; CI decides whether any needs a mock for the new read.

## R10. Overlap with other work

- **Spec 039 (PR #1237)** rewrites the wizard, Networking and user access. The new API handlers are separate files and the picker is a separate component, so only the call sites move. After 039 lands, the permission checks follow its rules, and the Secret list also applies the exclusions its save check adds.
- **Spec 052 (PR #1344)** keeps `GET /storage-classes` and its own field wrapper, and renders it with `ClusterPicker`.

## R11. What spec 039 changed (2026-12-31, `391a914cb`)

R1 to R3, R6 and R7 still hold. The rest is replaced where this section differs.

- **Fields**: field 3 is gone from the wizard, field 6 has its own dropdown (`KnownResourceField`), and `ScopedSettings.tsx` shows the address pool as a plain text box to people who may change only some fields.
- **Routes** (replaces R4 and R5): permissions are now per server and per field, so one route per form is the simplest match. A list route takes the permission of the save it serves: `POST /servers`, `settings.networking.edit` on `addressPool`, `PUT /servers/{name}` with a changed environment, and the general settings section. The reason R4 gave against a path under `/servers/{name}` no longer applies, because that path now checks `servers:write` without an owner fallback. `/managed-namespaces` with two permissions is not needed since only field 7 uses it.
- **Secrets**: the save check also refuses backup destinations, tunnel, RCON and service credentials. `serverCredentialUse.permits` is now shared by the save check and the list.
- **Permissions** (R8): the API already reads ConfigMaps in the credentials namespace, so only the pool rule is new.
- **Existing tests** (replaces R9): the settings page reads the lists and passes them to the Networking and Environment sections, and a section without a list shows the text box of today. So only `CreateServer.test.tsx` (three lines) and `Settings_gameconfig.test.tsx` (one line) need an edit: they wait for the box to appear. No assertion changes. The maintainer signs the exact lines off with T011.
- **Chart tests** live in `charts/tests/check_*.py`.
