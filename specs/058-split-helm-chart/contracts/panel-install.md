# Contract: installing and upgrading add-ons from the panel

User Story 6, FR-030 to FR-039, OD-6. Off unless `addonInstaller.enabled=true` in the main chart.

## The parts

| Part | Does | May |
|---|---|---|
| Dashboard | Shows the buttons and the short form | Nothing more than the API lets it |
| API | Checks who asks and what for, writes the audit row, writes the request, reads the status, records the result | `get`, `update` on the ConfigMap `gameplane-addon-requests`; `get` on `gameplane-addon-installer` |
| `gameplane-addon-installer` | Checks the request again and runs Helm on the add-on charts inside its own image | Every kind the add-on charts create, and every right they hand out |

The installer is a Deployment with one replica and the `Recreate` strategy. It listens on nothing, reaches only the Kubernetes API (its NetworkPolicy stays when `networkPolicies.enabled` is false) and needs no registry: the image holds Helm 4 and the seven charts of its own release. `addonInstaller.enabled` is refused with `api.standalone` and without the API, because those installs have nobody to ask or no cluster access.

## The setting

| Value | Default |
|---|---|
| `addonInstaller.enabled` | `false` |
| `addonInstaller.resources`, `nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName` | As for the other parts |

Off, the chart renders no Deployment, account, role or ConfigMap of the installer, and the API has no route to ask for a run.

## The API

`GET /admin/addons` gains, only while the setting is on:

- `install`: `available` (the installer reported within its last minutes), `allowed` (the caller is the main admin), `version` (what would be installed), `namespace`.
- per add-on: `manager` (`argocd`, `flux` or `other`; absent for Helm; the dashboard names it in every state), `action` (`install` or `upgrade`, only for the main admin and only when it can be asked for now), `run` (`action`, `state` `running` or `failed`, `requestedBy`, `startedAt`, `error`). A run that succeeded disappears once the panel sees the add-on, and a failed one once Helm has deployed the add-on since.

When Helm has an add-on whose presence record is gone, the list shows it as installed and `unreadable`, and offers an upgrade: that writes the record again and keeps the settings.

`POST /admin/addons/{name}/runs` with `{"action": "install" | "upgrade", "settings": {"<key>": "<answer>"}}`:

| Answer | When |
|---|---|
| 202 | Written to the audit log and handed to the installer |
| 400 | Another action or field, a setting the form does not have, an answer it refuses, a required answer missing |
| 403 | The caller is not the main admin |
| 404 | Not one of the seven add-ons, or the setting is off |
| 409 | A run of this add-on is active, or the action does not fit its state |
| 503 | The installer does not answer |

## The short form (OD-6)

The keys live in `addon/form.go` and nowhere else; the API and the installer both check with it. A key is never a Helm value.

| Add-on | Required | Optional |
|---|---|---|
| `dns` | `providers` (`cloudflare`, `ovh`, `hetzner`, `rfc2136`, `zone`, comma-separated) | `zoneServiceType` |
| `sftp` | | `serviceType`, `publicAddress` |
| `audit-syslog-bridge` | `collectorAddress` | `protocol` (`tcp`, `tls`, `udp`) |
| `monitoring` | `prometheusNamespace` | `releaseLabel` |
| `telemetry-receiver` | | `storageSize` |
| `node-diagnostics` | | `storageClass` |
| `mcp-server` | | |

An upgrade takes no settings. A bare IPv6 address is written in brackets, and the API refuses a `publicAddress` that the SFTP pages could not show.

## A run

1. The API checks the caller, the add-on, the action and the settings, writes the result of the run before it if that is not in the audit log yet, writes the audit row, then the request (`gameplane-addon-requests`, one key per add-on: `id`, `action`, `settings`, `requestedBy`, `requestedAt`). Without the audit row nothing is asked for. If the request cannot be written, a second row says so (`not started` with 409, `not confirmed` with 500). Every row names the run ID.
2. The installer reads the requests every 3 seconds. It decodes each one with the same check, and refuses a request older than 15 minutes, an add-on that Argo CD, Flux or someone else manages, a version newer than its own, and an install of an add-on that Helm has deployed before, because it would reset the settings.
3. It runs `helm upgrade gameplane-<name> <chart> --namespace <own namespace> --wait --timeout 5m0s`, with `--install --reset-values --values -` for an install and `--reset-then-reuse-values` for an upgrade: the settings stay, and settings new in this version get their default (FR-037). `--labels gameplane.local/addon-attempt=<run>-<attempt>` marks the revision as the installer's own.
4. It writes the run to `gameplane-addon-installer` (one key per add-on) with the end of Helm's own words when it failed. One run per add-on is active at a time; different add-ons run side by side. An installer that restarts takes an interrupted run up again, three times at most. It then removes the unfinished Helm revision, but only its own: the newest revision whose attempt label no older one has, because Helm copies the labels to the next revision. Any other unfinished revision may be an admin's command at work, whatever its age, so the run is refused with the name of the Secret to delete when it was cut off.
5. The leading API replica writes the result to the audit log once per run (`addon_run_results`). A new request writes it first when it is still missing, so no result is overwritten unrecorded.

## Guarantees

- What the API can be made to ask for, also by an attacker who controls it, is a run of an official chart at the installer's version, in its own namespace, with answers the form accepts (FR-035).
- The result is an ordinary Helm release: `helm list`, `helm upgrade` and `helm uninstall` work on it, with Helm 3 and Helm 4.
- `charts/tests/check_addon_installer.py` fails when an add-on chart renders a kind, or hands out a right, that the installer's role does not cover.
