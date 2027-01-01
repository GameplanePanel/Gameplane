{{- /*
gameplane-lib.pkiParts renders the list of an add-on's parts that get a
certificate from the main release's issuer (spec 057). Takes
(dict "root" <root context> "name" <add-on name> "parts" <list>); a part is
(dict "role" "instance" "service" "calls"), and one with a service also serves.
The Secret is gameplane-pki-<role>, or gameplane-pki-<role>-<instance>. The
list goes with helm uninstall, and the issuer then removes the certificates.
*/ -}}
{{- define "gameplane-lib.pkiParts" -}}
{{- $root := .root -}}
{{- $list := list -}}
{{- range .parts -}}
{{- $part := dict "role" .role "calls" (.calls | default false) -}}
{{- with .instance }}{{ $_ := set $part "instance" . }}{{ end -}}
{{- with .service -}}
{{- $name := printf "%s.%s" . $root.Release.Namespace -}}
{{- $_ := set $part "serves" true -}}
{{- $_ := set $part "dnsNames" (list . $name (printf "%s.svc" $name) (printf "%s.svc.cluster.local" $name)) -}}
{{- end -}}
{{- $list = append $list $part -}}
{{- end -}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: gameplane-pki-parts-{{ .name }}
  namespace: {{ $root.Release.Namespace }}
  labels:
    app.kubernetes.io/name: {{ $root.Chart.Name }}
    gameplane.local/pki-parts: "true"
    {{- include "gameplane-lib.labels" $root | nindent 4 }}
data:
  parts.json: {{ $list | toJson | quote }}
{{- end -}}
