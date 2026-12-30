{{- /*
Spec 058: optional features are separate add-on charts. The settings that used
to turn them on in this chart are refused, so an upgrade never drops a running
feature without saying so (contracts/chart-values.md).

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
gameplane.refuseOldSettings fails the render once, naming every old setting
that is true with the command that installs its add-on. A setting that is
absent or false is ignored: --reuse-values keeps `enabled: false` in the stored
values of every upgraded install, and that is not an error. Only a real true
(or the string "true" from --set-string) counts.
*/ -}}
{{- define "gameplane.refuseOldSettings" -}}
{{- $found := list -}}
{{- range (include "gameplane.oldSettings" . | splitList "\n") -}}
{{- $fields := . | trim | splitList " " -}}
{{- if eq (len $fields) 2 -}}
{{- $setting := index $fields 0 -}}
{{- $chart := index $fields 1 -}}
{{- $value := $.Values -}}
{{- range (splitList "." $setting) -}}
{{- if kindIs "map" $value -}}
{{- $value = get $value . -}}
{{- else -}}
{{- $value = "" -}}
{{- end -}}
{{- end -}}
{{- if eq (toString $value) "true" -}}
{{- $found = append $found (printf "  %s=true\n    helm install %s oci://ghcr.io/gameplanepanel/charts/%s --version %s -n %s" $setting $chart $chart $.Chart.Version $.Release.Namespace) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $found -}}
{{- fail (printf "\n\nThis release of Gameplane ships optional features as separate add-on charts, and these settings no longer exist in the main chart:\n\n%s\n\nNothing was changed. To upgrade: remove each setting above from your values (or set it to false), upgrade this release, then run the command shown under it with the feature's own settings. Volumes, keys and identities are kept between the two steps. The feature is off until its add-on is installed.\nGuide: docs/upgrades/split-charts.md (https://github.com/GameplanePanel/Gameplane/blob/master/docs/upgrades/split-charts.md)\n" (join "\n" $found)) -}}
{{- end -}}
{{- end -}}
