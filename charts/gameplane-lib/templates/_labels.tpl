{{- /*
gameplane-lib.labels equals gameplane.labels of the main chart. It omits
app.kubernetes.io/name so each resource sets its own.
*/ -}}
{{- define "gameplane-lib.labels" -}}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- /*
gameplane-lib.placement renders the pod placement keys that are set. Takes the
values map that holds them, as gameplane.placement of the main chart does.
*/ -}}
{{- define "gameplane-lib.placement" -}}
{{- range $key := list "nodeSelector" "tolerations" "affinity" "topologySpreadConstraints" "priorityClassName" -}}
{{- with index $ $key }}
{{ $key }}: {{ toYaml . | nindent 2 }}
{{- end -}}
{{- end -}}
{{- end -}}
