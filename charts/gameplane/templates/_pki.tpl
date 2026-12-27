{{- /*
gameplane.pkiCA resolves the user's own CA as {"name","namespace"}, with an
empty name when Gameplane makes its own. api.agentMTLS.caSecretRef.name, where
it was set before spec 057, still counts.
*/ -}}
{{- define "gameplane.pkiCA" -}}
{{- $own := ((.Values.pki | default dict).caSecretRef | default dict).name | default "" -}}
{{- $old := .Values.api.agentMTLS.caSecretRef.name | default "gameplane-agent-ca" -}}
{{- if eq $old "gameplane-agent-ca" }}{{ $old = "" }}{{ end -}}
{{- if and $own $old (ne $own $old) -}}
{{- fail (printf "pki.caSecretRef.name (%s) and api.agentMTLS.caSecretRef.name (%s) name different CAs; set only pki.caSecretRef.name" $own $old) -}}
{{- end -}}
{{- dict "name" ($own | default $old) "namespace" (include "gameplane.namespace" (.Values.operator.agentCASecretNamespace | default .Release.Namespace)) | toJson -}}
{{- end -}}

{{- /* gameplane.pkiSeconds reads a duration such as 2160h, 90m or 3600s. Takes (dict "name" "value"). */ -}}
{{- define "gameplane.pkiSeconds" -}}
{{- if not (regexMatch "^[1-9][0-9]{0,6}[hms]$" (toString .value)) -}}
{{- fail (printf "%s must be a whole number of hours, minutes or seconds, such as 2160h (got %q)" .name (toString .value)) -}}
{{- end -}}
{{- $unit := regexFind "[hms]$" .value -}}
{{- mul (regexFind "^[0-9]+" .value | int64) (index (dict "h" 3600 "m" 60 "s" 1) $unit | int64) -}}
{{- end -}}

{{- /* gameplane.pkiLifetimes returns the checked {"lifetime","renewBefore"}. */ -}}
{{- define "gameplane.pkiLifetimes" -}}
{{- $pki := .Values.pki | default dict -}}
{{- $lifetime := $pki.certificateLifetime | default "2160h" -}}
{{- $renew := $pki.renewBefore | default "720h" -}}
{{- $lifetimeSeconds := include "gameplane.pkiSeconds" (dict "name" "pki.certificateLifetime" "value" $lifetime) | int64 -}}
{{- $renewSeconds := include "gameplane.pkiSeconds" (dict "name" "pki.renewBefore" "value" $renew) | int64 -}}
{{- if lt $lifetimeSeconds 3600 -}}
{{- fail (printf "pki.certificateLifetime must be at least 1h (got %s)" $lifetime) -}}
{{- end -}}
{{- if lt $renewSeconds 600 -}}
{{- fail (printf "pki.renewBefore must be at least 10m, the time a new certificate needs to reach every Pod (got %s)" $renew) -}}
{{- end -}}
{{- if gt (mul $renewSeconds 2) $lifetimeSeconds -}}
{{- fail (printf "pki.renewBefore (%s) must be at most half of pki.certificateLifetime (%s)" $renew $lifetime) -}}
{{- end -}}
{{- dict "lifetime" $lifetime "renewBefore" $renew | toJson -}}
{{- end -}}

{{- /* gameplane.pkiServiceNames lists the DNS names of a Service. Takes
(dict "service" "namespace" "forwarded"). "forwarded" adds localhost, for the
part people reach through kubectl port-forward: its certificate then verifies
there too. */ -}}
{{- define "gameplane.pkiServiceNames" -}}
{{- $name := printf "%s.%s" .service .namespace -}}
{{- $names := list .service $name (printf "%s.svc" $name) (printf "%s.svc.cluster.local" $name) -}}
{{- if .forwarded -}}{{- $names = append $names "localhost" -}}{{- end -}}
{{- $names | toJson -}}
{{- end -}}

{{- /* gameplane.pkiParts lists the parts of this release that get a certificate. */ -}}
{{- define "gameplane.pkiParts" -}}
{{- $parts := list -}}
{{- if eq (include "gameplane.apiEnabled" .) "true" -}}
{{- $parts = append $parts (dict "role" "api" "serves" true "calls" true "dnsNames" (include "gameplane.pkiServiceNames" (dict "service" "gameplane-api" "namespace" .Release.Namespace "forwarded" (not .Values.web.enabled)) | fromJsonArray)) -}}
{{- if .Values.web.enabled -}}
{{- $parts = append $parts (dict "role" "web" "serves" true "calls" true "dnsNames" (include "gameplane.pkiServiceNames" (dict "service" "gameplane-web" "namespace" .Release.Namespace "forwarded" true) | fromJsonArray)) -}}
{{- end -}}
{{- end -}}
{{- if eq (include "gameplane.operatorEnabled" .) "true" -}}
{{- $parts = append $parts (dict "role" "operator" "serves" true "calls" true "dnsNames" (include "gameplane.pkiServiceNames" (dict "service" "gameplane-operator" "namespace" .Release.Namespace) | fromJsonArray)) -}}
{{- end -}}
{{- if (.Values.gateway | default dict).enabled -}}
{{- $parts = append $parts (dict "role" "gateway" "calls" true) -}}
{{- end -}}
{{- $parts | toJson -}}
{{- end -}}
