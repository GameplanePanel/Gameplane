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

{{- /*
gameplane-lib.scrapeTLS renders the scheme and tlsConfig of a monitor endpoint:
every metrics port of Gameplane needs the monitoring certificate (spec 057).
Takes (dict "serverName" <name in the target's certificate>). The Secret must be
in the namespace of the monitor, so monitors live in the release namespace.
*/ -}}
{{- define "gameplane-lib.scrapeTLS" -}}
scheme: https
tlsConfig:
  serverName: {{ .serverName }}
  ca: { secret: { name: gameplane-pki-monitoring, key: ca.crt } }
  cert: { secret: { name: gameplane-pki-monitoring, key: tls.crt } }
  keySecret: { name: gameplane-pki-monitoring, key: tls.key }
{{- end -}}
