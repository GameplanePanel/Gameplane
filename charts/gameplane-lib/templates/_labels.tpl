{{- /*
gameplane-lib.labels equals gameplane.labels of the main chart. It omits
app.kubernetes.io/name so each resource sets its own.
*/ -}}
{{- define "gameplane-lib.labels" -}}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}
