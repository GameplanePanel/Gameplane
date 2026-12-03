{{- /* DNS record managers (spec 046) helpers. Everything is off unless dns.enabled. */ -}}

{{- /* "true" when the DNS layer is on. dns is absent after --reuse-values from a release that predates it. */ -}}
{{- define "gameplane.dnsEnabled" -}}
{{- if ((.Values.dns | default dict).enabled) -}}true{{- end -}}
{{- end -}}

{{- /* JSON list of the enabled manager keys, in a fixed order. */ -}}
{{- define "gameplane.dnsManagers" -}}
{{- $managers := ((.Values.dns | default dict).managers | default dict) -}}
{{- $out := list -}}
{{- range $provider := list "cloudflare" "ovh" "hetzner" "rfc2136" "zone" -}}
{{- if (index $managers $provider | default dict).enabled -}}
{{- $out = append $out $provider -}}
{{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{- /* The namespace of the Admin DNSRecordSet: the control-plane namespace the API and the operator already share. */ -}}
{{- define "gameplane.dnsNamespace" -}}
{{- include "gameplane.operatorClusterCredentialsNamespace" . -}}
{{- end -}}

{{- /*
The namespace of the hosted zones' TSIG Secrets, which only the zone manager reads: the
control-plane namespace plus "-dns" (OD-10). The chart creates it and nothing else lives there,
because a manager's Role can read every Secret of the namespace it is bound in. The name is a
fixed convention, not a value: the API derives the same name for each cluster it writes zones to.
*/ -}}
{{- define "gameplane.dnsCredentialsNamespace" -}}
{{- printf "%s-dns" (include "gameplane.dnsNamespace" .) -}}
{{- end -}}

{{- /*
The namespace whose Secrets one manager reads (review 3, F14): "<control-plane ns>-dns-<provider>"
for a provider manager, so a provider manager reaches only its own provider's credentials, and the
TSIG namespace above for the zone manager. Called with (list $ "<provider>"). The API derives the
same names (dnsProviderSecretNamespace).
*/ -}}
{{- define "gameplane.dnsManagerNamespace" -}}
{{- $ctx := index . 0 -}}
{{- $provider := index . 1 -}}
{{- if eq $provider "zone" -}}
{{- include "gameplane.dnsCredentialsNamespace" $ctx -}}
{{- else -}}
{{- printf "%s-%s" (include "gameplane.dnsCredentialsNamespace" $ctx) $provider -}}
{{- end -}}
{{- end -}}

{{- /*
Every DNS Secret namespace the chart creates, as a JSON list: the TSIG namespace, then one
namespace per enabled provider manager.
*/ -}}
{{- define "gameplane.dnsSecretNamespaces" -}}
{{- $out := list (include "gameplane.dnsCredentialsNamespace" .) -}}
{{- range $provider := include "gameplane.dnsManagers" . | fromJsonArray -}}
{{- $out = append $out (include "gameplane.dnsManagerNamespace" (list $ $provider)) -}}
{{- end -}}
{{- $out | uniq | toJson -}}
{{- end -}}

{{- /*
Cluster identity that goes into ownership markers (TXT value v=1;cluster=<id>;...). It must be stable
and unique per cluster. An explicit dns.clusterID wins; then gateway.clusterID; then the UID of
kube-system, which lookup returns on a live install or upgrade. An offline render has none of these
and fails rather than invent an identity that would change on the next render.
Once chosen, the identity is kept in the ConfigMap gameplane-dns-identity and reused: a derived value
(gateway.clusterID, kube-system UID) that changes later is ignored, and an explicit dns.clusterID that
differs from the stored one fails the render.
*/ -}}
{{- define "gameplane.dnsClusterID" -}}
{{- $id := (.Values.dns | default dict).clusterID | default ((.Values.gateway | default dict).clusterID) | default "" -}}
{{- if not $id -}}
{{- $id = dig "metadata" "uid" "" (lookup "v1" "Namespace" "" "kube-system" | default dict) -}}
{{- end -}}
{{- /* The identity in use is stored in a ConfigMap, so a later change of gateway.clusterID cannot silently orphan every published record. */ -}}
{{- $stored := dig "data" "clusterID" "" (lookup "v1" "ConfigMap" .Release.Namespace "gameplane-dns-identity" | default dict) -}}
{{- if and $stored $id (ne (toString $stored) (toString $id)) -}}
{{- if (.Values.dns | default dict).clusterID -}}
{{- fail (printf "dns.clusterID %q differs from the identity %q this cluster already publishes records with: records carrying the old identity would no longer be managed. Set dns.clusterID=%s, or delete the ConfigMap gameplane-dns-identity to adopt the new identity on purpose" $id $stored $stored) -}}
{{- end -}}
{{- $id = $stored -}}
{{- end -}}
{{- if and $stored (not $id) -}}
{{- $id = $stored -}}
{{- end -}}
{{- if not $id -}}
{{- fail "dns.enabled needs a cluster identity for ownership markers: set dns.clusterID (a stable lowercase DNS label, unique among the clusters that share a zone)" -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" (toString $id)) -}}
{{- fail (printf "dns.clusterID %q must be 1-63 lowercase letters, digits or hyphens" $id) -}}
{{- end -}}
{{- if gt (len (toString $id)) 63 -}}
{{- fail (printf "dns.clusterID %q must be 1-63 lowercase letters, digits or hyphens" $id) -}}
{{- end -}}
{{- $id -}}
{{- end -}}

{{- /*
gameplane.dnsImage renders one DNS image. Takes (list <root> <component> <image values>). With
repository and tag both empty it is the chart's usual {image.registry}/<component>:<tag> reference
(image.digests applies); otherwise the pieces that are set replace the defaults.
*/ -}}
{{- define "gameplane.dnsImage" -}}
{{- $root := index . 0 -}}
{{- $name := index . 1 -}}
{{- $cfg := index . 2 | default dict -}}
{{- if or $cfg.repository $cfg.tag -}}
{{- printf "%s:%s" ($cfg.repository | default (printf "%s/%s" $root.Values.image.registry $name)) ($cfg.tag | default (include "gameplane.imageTag" $root)) -}}
{{- else -}}
{{- include "gameplane.componentImage" (list $root $name) -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.dnsPullPolicy" -}}
{{- $root := index . 0 -}}
{{- $cfg := index . 1 | default dict -}}
{{- if or $cfg.repository $cfg.tag -}}{{ $root.Values.image.pullPolicy }}{{- else -}}{{ include "gameplane.imagePullPolicy" $root }}{{- end -}}
{{- end -}}

{{- /* Source peers for kubelet probes: networkPolicies.kubeletCIDRs, else RFC1918 and link-local. */ -}}
{{- define "gameplane.dnsKubeletPeers" -}}
{{- $cidrs := (.Values.networkPolicies.kubeletCIDRs | default (list)) -}}
{{- if not $cidrs -}}
{{- $cidrs = list "10.0.0.0/8" "172.16.0.0/12" "192.168.0.0/16" "169.254.0.0/16" -}}
{{- end -}}
{{- range $cidrs }}
- ipBlock: { cidr: {{ . | quote }} }
{{- end -}}
{{- end -}}
