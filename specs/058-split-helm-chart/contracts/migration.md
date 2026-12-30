# Contract: the automatic move (spec 058, OD-7)

`helm upgrade` of the main chart from a release before the split installs the add-ons of the features that were on, with their old settings and data. It is on by default. It is a step of the main chart's upgrade; nothing of it exists in an install or a later upgrade.

## Setting

| Value of `gameplane` | Default | Meaning |
|---|---|---|
| `addonMigration.enabled` | `true` | `false` stops the upgrade with the list of commands instead ([chart-values.md](chart-values.md)). Absent, as with `--reuse-values`, counts as `true` |

## When a feature moves

An old setting that is on is handled by the first row that fits:

| Case | Result |
|---|---|
| A render without a cluster (Argo CD, `helm template`), a first install, or `addonMigration.enabled=false` | The upgrade stops and changes nothing |
| The install has no `gameplane-install` record, so it is from before the split | The feature moves |
| An earlier move did not finish: the feature's key is still in the Secret below | It is tried again |
| The add-on is installed | The old setting has no effect and is ignored |
| Anything else, such as an old setting added after the split | The upgrade stops and changes nothing |

One setting that cannot move stops the whole upgrade.

## Steps

| Hook, weight | Object | What it does |
|---|---|---|
| pre-upgrade, -20 | Secret `gameplane-addon-migration` | `values.json` with the old settings, and one key per add-on to install |
| pre-upgrade, -15 | Job `gameplane-addon-migration-check` | Reads the Secret with the installer's image, without a token. An image that cannot be pulled or settings that cannot be read stop the upgrade here, before any change |
| pre-upgrade, -10 | The [hand-over step](handover.md) | Keeps the data, keys and addresses |
| | The main upgrade | The features stop |
| post-upgrade, -5 | ServiceAccount, ClusterRole and ClusterRoleBinding `<release>-<namespace>-addon-migration` | The rights of the panel's installer ([panel-install.md](panel-install.md)) |
| post-upgrade, 0 | Job `gameplane-addon-migration` | Installs the add-ons side by side with the charts of its image |

A feature is off from the main upgrade until its add-on runs.

## The Job

- It tries each add-on every 10 seconds, for 3 minutes in all. It does not wait for the add-on's Pods.
- It installs with server-side apply and `--force-conflicts`. The data it takes over carries the labels of the program that wrote it, and after Flux that is `helm-controller`, not `helm`. Tried on a kind cluster on 2026-12-29 with helm-controller 1.7.1: without the flag DNS, SFTP, the syslog bridge and the telemetry receiver failed, with it all seven were installed on the first try.
- An add-on that is already a deployed release, or that Argo CD or Flux applies, is left alone and counts as done.
- It takes a finished add-on off the Secret and deletes the Secret with the last one.
- It writes a failure to the ConfigMap `gameplane-addon-migration`, one key per add-on, in the shape of `Run` in [panel-install.md](panel-install.md). Its text is Helm's own reason.
- It ends well in every case, so a failed add-on never fails the main upgrade.
- It deletes its ClusterRoleBinding itself, with a time limit of its own, also when Kubernetes stops the Pod. Helm deletes the rest, after success and after failure.
- It makes itself the owner of its ServiceAccount. If both `helm` and the Job are cut off, Kubernetes deletes the account with the Job, one hour after the Job ended, and the binding that stays gives no right.
- A telemetry receiver that ran without a volume, because its values had no `persistence` block, keeps running without one. The template finds that out from the live objects: a values file without the block meant a volume.

## A failed add-on

Its data is kept and the panel runs without the feature. `GET /admin/addons` shows the failure as `run`, with or without `addonInstaller.enabled`, until the add-on is installed or the panel has another version. The same upgrade run once more tries it again; the add-on's own install command works too.

## Settings

Each old block goes to its add-on as [chart-values.md](chart-values.md) lists it. In addition:

- the pull policy and the pinned digests of the add-on's images go along; registry, tag and pull secrets come from the main install, as for every add-on;
- `serviceMonitors` and `prometheusRules` that were on also turn on the monitor and the alert of DNS, SFTP and, with a dashboard token, the telemetry receiver, which had followed them;
- the three switches of the monitoring add-on are always written out, because they are on by default there.

## Limits

- The Secret holds settings, not credentials: the old settings name Secrets, they do not contain them.
- Helm's `--timeout` applies to each Job. Below its default of 5 minutes it can end the wait, and so fail the upgrade command, while the Job still works. The next upgrade picks up what is left.
- An add-on installed this way by Flux's Helm controller is a Helm release that is not in Git until someone adds its HelmRelease.
