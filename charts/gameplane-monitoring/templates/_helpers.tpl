{{- /*
gameplane-monitoring.databaseScraped is "true" when Prometheus can read the
metrics of the bundled panel database (spec 055): the main install runs one,
monitors are on, and either the namespace of Prometheus is named, which opens
port 9187 to it, or the administrator brings the scrape policies. Without one
of them the port stays closed, so the PodMonitor and the alerts that read
those metrics are left out instead of raising a false alarm.
*/ -}}
{{- define "gameplane-monitoring.databaseScraped" -}}
{{- $install := include "gameplane-lib.install" . | fromJson -}}
{{- $m := .Values.serviceMonitors -}}
{{- if and (gt (int $install.databaseInstances) 0) $m.enabled (or $m.scrapeNamespaceSelector $m.externallyManagedPolicy) -}}true{{- end -}}
{{- end -}}
