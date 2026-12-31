# Quickstart: checking the split (spec 058)

Run on a disposable cluster (kind or a test cluster), never on a real install. `$V` is the split release's version, `$P` the last release before it. Names and fields are in [contracts/](contracts/).

## 1. A fresh panel and one add-on (User Story 3)

1. Install the main chart at `$V` with default settings. Expect a working panel and, in Admin Settings, Add-ons, seven rows "not installed".
2. `helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp --version $V -n gameplane --set publicAddress=sftp.example.test`.
3. Within 2 minutes: the Add-ons row shows SFTP installed at `$V`, the profile shows the SFTP address, and an SFTP login works. `helm get values gameplane` is unchanged.
4. `helm uninstall gameplane-sftp -n gameplane`. Within 2 minutes the panel stops offering SFTP. The host key Secret still exists.
5. Install it again: the host key fingerprint is the same as in step 3.
6. Install an add-on under another release name, and in another namespace. Expect each to stop with the right command in the message.

## 2. Moving a panel (User Story 1)

1. Install `$P` with DNS (one zone, one server record), SFTP on a LoadBalancer, the telemetry receiver with at least one stored report, the bridge, monitoring and the MCP server. Note: zone and record list, the records at the test provider, the SFTP host key fingerprint and Service address, the telemetry history, the bridge's token.
2. `helm upgrade gameplane ... --version $V --reuse-values`. Expect every feature moved: `helm list` shows the add-ons, the Add-ons section lists them, no ClusterRoleBinding ends in `addon-migration`, and step 5 holds. Run it again: nothing changes. Then repeat from step 1 with `--set addonMigration.enabled=false` and go on:
   expect a refusal that names all six features and their add-on commands. Check that no object changed.
3. Remove the old settings, upgrade again. Expect success. Check: the panel works; the features are off; every object of the [hand-over list](contracts/handover.md#the-list) exists with the marks; the records at the provider are untouched.
4. Install each add-on with the commands from the upgrade guide.
5. Compare with the notes of step 1: everything is equal (SC-002, SC-003), an SFTP client connects without a host key warning, the telemetry history is there.
6. Time steps 2 to 5 (SC-004: under 30 minutes).

## 3. A panel with nothing to move

Install `$P` with defaults, upgrade to `$V` with unchanged settings. Expect no refusal and no extra step (SC-005).

## 4. Versions (User Story 4)

With the main chart and one add-on at `$V`, upgrade only the main chart to the next release. Expect the install notes and Admin Settings to say the add-on is behind, with its upgrade command. Try to install an add-on of another minor version: expect a refusal that names both versions.

## 5. Size (User Story 2)

`hack/check-chart-size.sh` prints every chart under its budget. Embed the packaged main chart in a k3s `HelmChart` object and apply it with client-side apply: it is accepted.

## 6. Argo CD and Flux

Flux: repeat section 2 with the panel as a HelmRelease. Expect the same automatic move, then add one HelmRelease per add-on and expect Flux to take the releases over.

Argo CD renders without a cluster, so nothing moves by itself there: a sync with the old settings on is refused. Follow the Argo CD steps of [the upgrade guide](../../docs/upgrades/split-charts.md#argo-cd) with one application per chart and pruning on. Expect step 5 of section 2 to hold and no pruned data.

## 7. The way back

After section 2, uninstall the add-ons, run the guide's give-back commands, roll the main release back to `$P`. Expect the features to work from the main chart again with the same data.
