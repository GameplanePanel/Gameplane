{{- /* The Restricted security context every Gameplane part runs with. */ -}}
{{- define "gameplane-lib.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
seccompProfile: { type: RuntimeDefault }
{{- end -}}

{{- define "gameplane-lib.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities: { drop: [ALL] }
{{- end -}}
