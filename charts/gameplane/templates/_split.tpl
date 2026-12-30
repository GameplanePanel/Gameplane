{{- /*
Spec 058: optional features are separate add-on charts. An upgrade that still
has one of the settings that used to turn them on moves the feature to its
add-on (contracts/migration.md); where that is not possible the setting is
refused, so a running feature is never dropped without saying so.

gameplane.oldSettings lists them, one per line: the dotted path of the old
setting, then the add-on chart that replaces it. An add-on's PR adds its line.
*/ -}}
{{- define "gameplane.oldSettings" -}}
api.audit.webhook.syslogBridge.enabled gameplane-audit-syslog-bridge
api.telemetry.receiver.enabled gameplane-telemetry-receiver
capture.nodeDiagnostics.enabled gameplane-node-diagnostics
dns.enabled gameplane-dns
grafanaDashboards.enabled gameplane-monitoring
mcpServer.enabled gameplane-mcp-server
prometheusRules.enabled gameplane-monitoring
serviceMonitors.enabled gameplane-monitoring
sftp.enabled gameplane-sftp
{{- end -}}

{{- /*
gameplane.oldFeatures sorts the old settings that are on, as JSON with two
lists. "move": add-ons this upgrade installs. "refuse": lines for the message
of gameplane.refuseOldSettings.

A setting that is absent or false is ignored: --reuse-values keeps `enabled:
false` in the stored values of every upgraded install. Only a real true (or
the string "true" from --set-string) counts.

A feature moves in a real upgrade on a live cluster when the install is from
before the split (no install record yet), or when an earlier upgrade could not
finish the move (its key is still in the migration Secret). An old setting
whose add-on is installed has no effect and is ignored.
*/ -}}
{{- define "gameplane.oldFeatures" -}}
{{- $move := list -}}
{{- $refuse := list -}}
{{- $upgrade := and .Release.IsUpgrade (not (empty (lookup "v1" "Namespace" "" "kube-system"))) -}}
{{- $auto := and $upgrade (ne (toString (dig "enabled" true (.Values.addonMigration | default dict))) "false") -}}
{{- $beforeSplit := empty (lookup "v1" "ConfigMap" .Release.Namespace "gameplane-install") -}}
{{- $unfinished := (lookup "v1" "Secret" .Release.Namespace "gameplane-addon-migration" | default dict).data | default dict -}}
{{- range (include "gameplane.oldSettings" . | splitList "\n") -}}
{{- $fields := . | trim | splitList " " -}}
{{- if eq (len $fields) 2 -}}
{{- $setting := index $fields 0 -}}
{{- $chart := index $fields 1 -}}
{{- $addon := trimPrefix "gameplane-" $chart -}}
{{- $value := $.Values -}}
{{- range (splitList "." $setting) -}}
{{- if kindIs "map" $value -}}
{{- $value = get $value . -}}
{{- else -}}
{{- $value = "" -}}
{{- end -}}
{{- end -}}
{{- if eq (toString $value) "true" -}}
{{- $record := lookup "v1" "ConfigMap" $.Release.Namespace (printf "gameplane-addon-%s" $addon) | default dict -}}
{{- $owner := dig "metadata" "annotations" "meta.helm.sh/release-name" "" $record -}}
{{- if and $auto (or $beforeSplit (hasKey $unfinished $addon)) -}}
{{- $move = append $move $addon -}}
{{- else if not (and $upgrade $record (ne $owner $.Release.Name)) -}}
{{- $refuse = append $refuse (printf "  %s=true\n    helm install %s oci://ghcr.io/gameplanepanel/charts/%s --version %s -n %s" $setting $chart $chart $.Chart.Version $.Release.Namespace) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- dict "move" ($move | uniq | sortAlpha) "refuse" $refuse | toJson -}}
{{- end -}}

{{- /* gameplane.refuseOldSettings fails the render once, naming every old setting that cannot be moved. */ -}}
{{- define "gameplane.refuseOldSettings" -}}
{{- with (include "gameplane.oldFeatures" . | fromJson).refuse -}}
{{- fail (printf "\n\nThis release of Gameplane ships optional features as separate add-on charts, and these settings no longer exist in the main chart:\n\n%s\n\nNothing was changed. To upgrade: remove each setting above from your values (or set it to false), upgrade this release, then run the command shown under it with the feature's own settings. Volumes, keys and identities are kept between the two steps. The feature is off until its add-on is installed.\nGuide: docs/upgrades/split-charts.md (https://github.com/GameplanePanel/Gameplane/blob/master/docs/upgrades/split-charts.md)\n" (join "\n" .)) -}}
{{- end -}}
{{- end -}}

{{- /*
gameplane.addonInstallerRules: every kind the add-on charts create, and every
right they give to their own parts, because Kubernetes lets nobody hand out a
right they do not hold. Close to cluster admin, since add-ons create namespaces
and cluster roles. The panel's installer has them while addonInstaller.enabled
is true, and the migration Job for as long as it runs.
charts/tests/check_addon_installer.py compares this list with the charts.
*/ -}}
{{- define "gameplane.addonInstallerRules" -}}
- apiGroups: [""]
  resources: [namespaces, configmaps, secrets, services, serviceaccounts, persistentvolumeclaims, resourcequotas, pods]
  verbs: &manage [get, list, watch, create, update, patch, delete]
- apiGroups: [apps]
  resources: [deployments]
  verbs: *manage
- apiGroups: [batch]
  resources: [jobs]
  verbs: *manage
- apiGroups: [policy]
  resources: [poddisruptionbudgets]
  verbs: *manage
- apiGroups: [networking.k8s.io]
  resources: [networkpolicies]
  verbs: *manage
- apiGroups: [cilium.io]
  resources: [ciliumnetworkpolicies]
  verbs: *manage
- apiGroups: [monitoring.coreos.com]
  resources: [servicemonitors, podmonitors, prometheusrules]
  verbs: *manage
- apiGroups: [rbac.authorization.k8s.io]
  resources: [roles, rolebindings, clusterroles, clusterrolebindings]
  verbs: *manage
- apiGroups: [gameplane.local]
  resources: [dnszones, dnszones/status, dnszones/finalizers, dnsrecordsets, dnsrecordsets/status, dnsrecordsets/finalizers]
  verbs: *manage
- apiGroups: [gameplane.local]
  resources: [gametemplates, modules, modulesources, gameservers, backups, backupschedules, restores]
  verbs: &read [get, list, watch]
- apiGroups: [""]
  resources: [events, pods/log]
  verbs: *read
# Read by Helm: whether a workload is ready, and the API server's addresses.
- apiGroups: [apps]
  resources: [replicasets]
  verbs: *read
- apiGroups: [discovery.k8s.io]
  resources: [endpointslices]
  verbs: *read
{{- end -}}
