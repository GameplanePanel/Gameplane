{{- /*
gameplane-lib.scrapeIngress renders one NetworkPolicy ingress rule that opens a
metrics port to the namespace of Prometheus. Takes (dict "selector" <namespace
selector> "port" <port>); the caller renders it only when a selector is set.
*/ -}}
{{- define "gameplane-lib.scrapeIngress" -}}
- from:
    - namespaceSelector:
        {{- toYaml .selector | nindent 8 }}
  ports:
    - { protocol: TCP, port: {{ .port }} }
{{- end -}}
