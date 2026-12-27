{{- /* DNS record managers (spec 046) helpers. */ -}}

{{- /* JSON list of the enabled manager keys, in a fixed order. */ -}}
{{- define "gameplane-dns.managers" -}}
{{- $managers := .Values.managers | default dict -}}
{{- $out := list -}}
{{- range $provider := list "cloudflare" "ovh" "hetzner" "rfc2136" "zone" -}}
{{- if (index $managers $provider | default dict).enabled -}}
{{- $out = append $out $provider -}}
{{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{- /* The namespace of the Admin DNSRecordSet: the control-plane namespace the API and the operator already share, from the install record. A render without a cluster must name it (validate-dns.yaml). */ -}}
{{- define "gameplane-dns.controlPlaneNamespace" -}}
{{- (include "gameplane-lib.install" . | fromJson).controlPlaneNamespace | default .Release.Namespace -}}
{{- end -}}

{{- /*
The namespace of the hosted zones' TSIG Secrets, which only the zone manager reads: the
control-plane namespace plus "-dns" (OD-10). The chart creates it and nothing else lives there,
because a manager's Role can read every Secret of the namespace it is bound in. The name is a
fixed convention, not a value: the API derives the same name for each cluster it writes zones to.
*/ -}}
{{- define "gameplane-dns.credentialsNamespace" -}}
{{- printf "%s-dns" (include "gameplane-dns.controlPlaneNamespace" .) -}}
{{- end -}}

{{- /*
The namespace whose Secrets one manager reads (review 3, F14): "<control-plane ns>-dns-<provider>"
for a provider manager, so a provider manager reaches only its own provider's credentials, and the
TSIG namespace above for the zone manager. Called with (list $ "<provider>"). The API derives the
same names (dnsProviderSecretNamespace).
*/ -}}
{{- define "gameplane-dns.managerNamespace" -}}
{{- $ctx := index . 0 -}}
{{- $provider := index . 1 -}}
{{- if eq $provider "zone" -}}
{{- include "gameplane-dns.credentialsNamespace" $ctx -}}
{{- else -}}
{{- printf "%s-%s" (include "gameplane-dns.credentialsNamespace" $ctx) $provider -}}
{{- end -}}
{{- end -}}

{{- /*
Every DNS Secret namespace the chart creates, as a JSON list: the TSIG namespace, then one
namespace per enabled provider manager.
*/ -}}
{{- define "gameplane-dns.secretNamespaces" -}}
{{- $out := list (include "gameplane-dns.credentialsNamespace" .) -}}
{{- range $provider := include "gameplane-dns.managers" . | fromJsonArray -}}
{{- $out = append $out (include "gameplane-dns.managerNamespace" (list $ $provider)) -}}
{{- end -}}
{{- $out | uniq | toJson -}}
{{- end -}}

{{- /*
Cluster identity that goes into ownership markers (TXT value v=1;cluster=<id>;...). It must be stable
and unique per cluster. An explicit clusterID wins; then the main install's (its gateway.clusterID);
then the UID of kube-system, which lookup returns on a live install or upgrade. An offline render has none of these
and fails rather than invent an identity that would change on the next render.
Once chosen, the identity is kept in the ConfigMap gameplane-dns-identity and reused: a derived value
(gateway.clusterID, kube-system UID) that changes later is ignored, and an explicit clusterID that
differs from the stored one fails the render.
*/ -}}
{{- define "gameplane-dns.clusterID" -}}
{{- $id := .Values.clusterID | default (include "gameplane-lib.install" . | fromJson).clusterID | default "" -}}
{{- if not $id -}}
{{- $id = dig "metadata" "uid" "" (lookup "v1" "Namespace" "" "kube-system" | default dict) -}}
{{- end -}}
{{- /* The identity in use is stored in a ConfigMap, so a later change of gateway.clusterID cannot silently orphan every published record. */ -}}
{{- $stored := dig "data" "clusterID" "" (lookup "v1" "ConfigMap" .Release.Namespace "gameplane-dns-identity" | default dict) -}}
{{- if and $stored $id (ne (toString $stored) (toString $id)) -}}
{{- if .Values.clusterID -}}
{{- fail (printf "clusterID %q differs from the identity %q this cluster already publishes records with: records carrying the old identity would no longer be managed. Set clusterID=%s, or delete the ConfigMap gameplane-dns-identity to adopt the new identity on purpose" $id $stored $stored) -}}
{{- end -}}
{{- $id = $stored -}}
{{- end -}}
{{- if and $stored (not $id) -}}
{{- $id = $stored -}}
{{- end -}}
{{- if not $id -}}
{{- fail "gameplane-dns needs a cluster identity for ownership markers: set clusterID (a stable lowercase DNS label, unique among the clusters that share a zone)" -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" (toString $id)) -}}
{{- fail (printf "clusterID %q must be 1-63 lowercase letters, digits or hyphens" $id) -}}
{{- end -}}
{{- if gt (len (toString $id)) 63 -}}
{{- fail (printf "clusterID %q must be 1-63 lowercase letters, digits or hyphens" $id) -}}
{{- end -}}
{{- $id -}}
{{- end -}}

{{- /*
gameplane-dns.image renders one DNS image. Takes (list <root> <component> <image values>). With
repository and tag both empty it is the chart's usual {image.registry}/<component>:<tag> reference
(image.digests applies); otherwise the pieces that are set replace the defaults.
*/ -}}
{{- define "gameplane-dns.image" -}}
{{- $root := index . 0 -}}
{{- $name := index . 1 -}}
{{- $cfg := index . 2 | default dict -}}
{{- if or $cfg.repository $cfg.tag -}}
{{- printf "%s:%s" ($cfg.repository | default (printf "%s/%s" (include "gameplane-lib.imageRegistry" $root) $name)) ($cfg.tag | default (include "gameplane-lib.imageTag" $root)) -}}
{{- else -}}
{{- include "gameplane-lib.image" (list $root $name) -}}
{{- end -}}
{{- end -}}

{{- define "gameplane-dns.pullPolicy" -}}
{{- $root := index . 0 -}}
{{- $cfg := index . 1 | default dict -}}
{{- if or $cfg.repository $cfg.tag -}}{{ $root.Values.image.pullPolicy | default "IfNotPresent" }}{{- else -}}{{ include "gameplane-lib.imagePullPolicy" $root }}{{- end -}}
{{- end -}}
