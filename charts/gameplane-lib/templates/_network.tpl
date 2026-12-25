{{- /*
Network rules an add-on shares with the main chart. The address ranges and the
Cilium mode are the main install's networkPolicies settings, read from its
install record, so nobody sets them twice. An add-on takes a later change over
with its next helm upgrade.
*/ -}}

{{- /* A comma-separated key of the install record as a JSON list, or the RFC1918 and link-local ranges. */ -}}
{{- define "gameplane-lib.cidrs" -}}
{{- $value := index (include "gameplane-lib.install" (index . 0) | fromJson) (index . 1) | default "" -}}
{{- if $value -}}{{ splitList "," $value | toJson }}
{{- else -}}{{ list "10.0.0.0/8" "172.16.0.0/12" "192.168.0.0/16" "169.254.0.0/16" | toJson }}
{{- end -}}
{{- end -}}

{{- /* Ranges a "public addresses only" egress rule leaves out, as a JSON list. */ -}}
{{- define "gameplane-lib.privateCIDRs" -}}
{{- include "gameplane-lib.cidrs" (list . "privateCIDRs") -}}
{{- end -}}

{{- /* Source peers of kubelet probes. */ -}}
{{- define "gameplane-lib.kubeletPeers" -}}
{{- range include "gameplane-lib.cidrs" (list . "kubeletCIDRs") | fromJsonArray }}
- ipBlock: { cidr: {{ . | quote }} }
{{- end -}}
{{- end -}}

{{- /*
Egress peers of the kube-apiserver, as gameplane.apiServerEgressPeers of the
main chart: an explicit list wins; otherwise the private ranges plus every
address the live cluster reports for the kubernetes Service, which on a
single-node cluster is often the node's public address.
*/ -}}
{{- define "gameplane-lib.apiServerEgressPeers" -}}
{{- $cidrs := include "gameplane-lib.cidrs" (list . "apiServerCIDRs") | fromJsonArray -}}
{{- if not (include "gameplane-lib.install" . | fromJson).apiServerCIDRs -}}
{{- $addresses := dig "spec" "clusterIPs" (list) (lookup "v1" "Service" "default" "kubernetes") -}}
{{- range $slice := dig "items" (list) (lookup "discovery.k8s.io/v1" "EndpointSlice" "default" "") -}}
{{- if eq (dig "metadata" "labels" "kubernetes.io/service-name" "" $slice) "kubernetes" -}}
{{- range dig "endpoints" (list) $slice -}}{{- $addresses = concat $addresses (dig "addresses" (list) .) -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- range $addresses -}}{{- $cidrs = append $cidrs (printf "%s/%s" . (ternary "128" "32" (contains ":" .))) -}}{{- end -}}
{{- end -}}
{{- range uniq $cidrs }}
- ipBlock: { cidr: {{ . | quote }} }
{{- end -}}
{{- end -}}

{{- /*
gameplane-lib.ciliumAPIServerPolicy opens the kube-apiserver to an add-on's
Pods under Cilium, which does not match node addresses against a CIDR rule.
Takes (dict "root" "name" "namespace" "selector"), as the main chart's
gameplane.ciliumAPIServerPolicy does, and starts with its own separator.
*/ -}}
{{- define "gameplane-lib.ciliumAPIServerPolicy" -}}
{{- $mode := (include "gameplane-lib.install" .root | fromJson).ciliumPolicies | default "auto" -}}
{{- if or (eq $mode "always") (and (eq $mode "auto") (.root.Capabilities.APIVersions.Has "cilium.io/v2/CiliumNetworkPolicy")) }}
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: {{ .name }}
  namespace: {{ .namespace }}
  labels: {{- include "gameplane-lib.labels" .root | nindent 4 }}
spec:
  endpointSelector: {{- toYaml .selector | nindent 4 }}
  egress:
    - toEntities: [kube-apiserver]
      toPorts:
        - ports:
            - { port: "443", protocol: TCP }
            - { port: "6443", protocol: TCP }
{{- end }}
{{- end -}}
