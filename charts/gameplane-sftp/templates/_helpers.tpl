{{- /* The Secret with the SFTP service token, for the SFTP pod and for the API that reads it.
useExistingLocalServiceToken keeps the reserved name, whatever serviceTokenSecret says. */ -}}
{{- define "gameplane-sftp.tokenSecret" -}}
{{- if .Values.useExistingLocalServiceToken -}}gameplane-sftp-service-token
{{- else -}}{{- .Values.serviceTokenSecret | default "gameplane-sftp-service-token" -}}{{- end -}}
{{- end -}}
