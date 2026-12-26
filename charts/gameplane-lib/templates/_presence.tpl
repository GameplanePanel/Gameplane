{{- /*
gameplane-lib.presence renders the add-on's presence record
(specs/058-split-helm-chart/contracts/addon-presence.md). Takes
(dict "root" <root context> "name" <add-on name> "data" <dict of extra keys>).
The API and the operator read it by its fixed name; it is an ordinary release
object, so it goes with helm uninstall.
*/ -}}
{{- define "gameplane-lib.presence" -}}
{{- $root := .root -}}
{{- $name := .name -}}
{{- if ne $root.Chart.Name (printf "gameplane-%s" $name) -}}
{{- fail (printf "presence record %q does not belong to chart %q" $name $root.Chart.Name) -}}
{{- end -}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: gameplane-addon-{{ $name }}
  namespace: {{ $root.Release.Namespace }}
  labels:
    app.kubernetes.io/name: {{ $root.Chart.Name }}
    gameplane.local/addon: {{ $name }}
    {{- include "gameplane-lib.labels" $root | nindent 4 }}
data:
  version: {{ $root.Chart.Version | quote }}
  schema: "1"
  {{- range $key, $value := (.data | default dict) }}
  {{- if or (eq $key "version") (eq $key "schema") }}
  {{- fail (printf "presence record %q: key %q is set by the library" $name $key) }}
  {{- end }}
  {{ $key }}: {{ toString $value | quote }}
  {{- end }}
{{- end -}}
