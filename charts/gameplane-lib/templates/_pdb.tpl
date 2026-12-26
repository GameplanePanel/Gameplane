{{- /*
gameplane-lib.podDisruptionBudget renders the budget of an add-on's Deployment
when pdb.enabled is on, with its own separator. Takes the root context; the
Deployment and its app.kubernetes.io/name label have the chart's name.
*/ -}}
{{- define "gameplane-lib.podDisruptionBudget" -}}
{{- $pdb := .Values.pdb | default dict -}}
{{- if $pdb.enabled -}}
{{- $minimum := not (kindIs "invalid" $pdb.minAvailable) -}}
{{- $maximum := not (kindIs "invalid" $pdb.maxUnavailable) -}}
{{- if and $minimum $maximum -}}
{{- fail "pdb must set only one of minAvailable or maxUnavailable" -}}
{{- end }}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ .Chart.Name }}
  namespace: {{ .Release.Namespace }}
  labels: {{- include "gameplane-lib.labels" . | nindent 4 }}
spec:
  {{- if $minimum }}
  minAvailable: {{ toYaml $pdb.minAvailable }}
  {{- else }}
  maxUnavailable: {{ $maximum | ternary $pdb.maxUnavailable 1 | toYaml }}
  {{- end }}
  selector:
    matchLabels:
      app.kubernetes.io/name: {{ .Chart.Name }}
      app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
{{- end -}}
