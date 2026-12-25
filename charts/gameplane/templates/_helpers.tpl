{{- /*
The release workflow removes the checkout annotation when it packages the
chart alongside matching release images. A checkout can contain newer flags.
*/}}
{{- define "gameplane.sourceEdge" -}}
{{- if and (not .Values.image.tag) (index .Chart.Annotations "gameplane.local/source-checkout") -}}
true
{{- end -}}
{{- end -}}

{{- define "gameplane.imageTag" -}}
{{- if include "gameplane.sourceEdge" . -}}edge
{{- else -}}{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{- define "gameplane.imagePullPolicy" -}}
{{- if include "gameplane.sourceEdge" . -}}Always
{{- else -}}{{ .Values.image.pullPolicy }}
{{- end -}}
{{- end -}}

{{- /*
gameplane.componentImage renders one first-party image reference. Takes
(list <root context> <component>). With image.digests.<component> set, the
reference is <registry>/<component>@<digest>: the kubelet then pulls exactly
that content, whatever a tag points at. Without it, <registry>/<component>:<tag>.
*/}}
{{- define "gameplane.componentImage" -}}
{{- $root := index . 0 -}}
{{- $name := index . 1 -}}
{{- $digest := index ($root.Values.image.digests | default dict) $name | default "" -}}
{{- if $digest -}}
{{- if not (regexMatch "^sha256:[0-9a-f]{64}$" $digest) -}}
{{- fail (printf "image.digests.%s must be sha256:<64 hex characters>, got %q" $name $digest) -}}
{{- end -}}
{{- printf "%s/%s@%s" $root.Values.image.registry $name $digest -}}
{{- else -}}
{{- printf "%s/%s:%s" $root.Values.image.registry $name (include "gameplane.imageTag" $root) -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.operatorImage" -}}
{{- include "gameplane.componentImage" (list . "operator") -}}
{{- end -}}

{{- define "gameplane.apiImage" -}}
{{- include "gameplane.componentImage" (list . "api") -}}
{{- end -}}

{{- define "gameplane.webImage" -}}
{{- include "gameplane.componentImage" (list . "web") -}}
{{- end -}}

{{- define "gameplane.agentImage" -}}
{{- if .Values.operator.agentImage -}}
{{- .Values.operator.agentImage -}}
{{- else -}}
{{- include "gameplane.componentImage" (list . "agent") -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.auditSyslogBridgeImage" -}}
{{- include "gameplane.componentImage" (list . "audit-syslog-bridge") -}}
{{- end -}}

{{- define "gameplane.telemetryReceiverImage" -}}
{{- include "gameplane.componentImage" (list . "telemetry-receiver") -}}
{{- end -}}

{{- define "gameplane.sentinelImage" -}}
{{- if .Values.operator.sentinelImage -}}
{{- .Values.operator.sentinelImage -}}
{{- else -}}
{{- include "gameplane.componentImage" (list . "sentinel") -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.tunnelFrpImage" -}}
{{- if .Values.operator.tunnelImages.frp -}}
{{- .Values.operator.tunnelImages.frp -}}
{{- else -}}
{{- include "gameplane.componentImage" (list . "tunnel-frp") -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.tunnelTailscaleImage" -}}
{{- if .Values.operator.tunnelImages.tailscale -}}
{{- .Values.operator.tunnelImages.tailscale -}}
{{- else -}}
{{- include "gameplane.componentImage" (list . "tunnel-tailscale") -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.tunnelPlayitImage" -}}
{{- if .Values.operator.tunnelImages.playit -}}
{{- .Values.operator.tunnelImages.playit -}}
{{- else -}}
{{- include "gameplane.componentImage" (list . "tunnel-playit") -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.mcpServerImage" -}}
{{- include "gameplane.componentImage" (list . "mcp-server") -}}
{{- end -}}

{{- define "gameplane.captureImage" -}}
{{- if .Values.capture.image -}}
{{- .Values.capture.image -}}
{{- else -}}
{{- include "gameplane.componentImage" (list . "capture-sidecar") -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.sftpImage" -}}
{{- if .Values.sftp.image -}}{{- .Values.sftp.image -}}
{{- else -}}{{- include "gameplane.componentImage" (list . "sftp") -}}{{- end -}}
{{- end -}}

{{- /* gameplane.sftpTokenSecret names the Secret with the SFTP service token, for the SFTP pod and for the API that
seeds it. useExistingLocalServiceToken keeps the reserved name, whatever serviceTokenSecret says. */ -}}
{{- define "gameplane.sftpTokenSecret" -}}
{{- if .Values.sftp.useExistingLocalServiceToken -}}gameplane-sftp-service-token
{{- else -}}{{- .Values.sftp.serviceTokenSecret | default "gameplane-sftp-service-token" -}}{{- end -}}
{{- end -}}

{{- /* gameplane.quantityBytes converts a Kubernetes quantity (Ki Mi Gi Ti Pi, k K M G T P, or digits) to an
integer byte count string. Helm has no quantity parser, so anything else fails the render. A YAML integer
arrives as float64, so it is formatted without an exponent. */ -}}
{{- define "gameplane.quantityBytes" -}}
{{- $raw := . -}}
{{- $s := "" -}}
{{- if kindIs "float64" $raw -}}{{- $s = printf "%.0f" $raw -}}{{- else -}}{{- $s = toString $raw | trim -}}{{- end -}}
{{- if not (regexMatch "^[0-9]+(Ki|Mi|Gi|Ti|Pi|k|K|M|G|T|P)?$" $s) -}}
{{- fail (printf "files.maxUploadSize %q must be a whole-number quantity such as 20Gi" $s) -}}
{{- end -}}
{{- $n := regexFind "^[0-9]+" $s | int64 -}}
{{- if lt $n 1 -}}{{- fail (printf "files.maxUploadSize %q must be greater than zero" $s) -}}{{- end -}}
{{- $u := regexFind "[A-Za-z]+$" $s -}}
{{- $m := dict "" 1 "Ki" 1024 "Mi" 1048576 "Gi" 1073741824 "Ti" 1099511627776 "Pi" 1125899906842624 "k" 1000 "K" 1000 "M" 1000000 "G" 1000000000 "T" 1000000000000 "P" 1000000000000000 -}}
{{- mul $n (index $m $u | int64) | int64 -}}
{{- end -}}

{{- /* gameplane.backupsQuantityBytes is gameplane.quantityBytes for backups.maxUploadSize (spec 041): same
parsing, with error messages that name the backups key. */ -}}
{{- define "gameplane.backupsQuantityBytes" -}}
{{- $raw := . -}}
{{- $s := "" -}}
{{- if kindIs "float64" $raw -}}{{- $s = printf "%.0f" $raw -}}{{- else -}}{{- $s = toString $raw | trim -}}{{- end -}}
{{- if not (regexMatch "^[0-9]+(Ki|Mi|Gi|Ti|Pi|k|K|M|G|T|P)?$" $s) -}}
{{- fail (printf "backups.maxUploadSize %q must be a whole-number quantity such as 20Gi" $s) -}}
{{- end -}}
{{- $n := regexFind "^[0-9]+" $s | int64 -}}
{{- if lt $n 1 -}}{{- fail (printf "backups.maxUploadSize %q must be greater than zero" $s) -}}{{- end -}}
{{- $u := regexFind "[A-Za-z]+$" $s -}}
{{- $m := dict "" 1 "Ki" 1024 "Mi" 1048576 "Gi" 1073741824 "Ti" 1099511627776 "Pi" 1125899906842624 "k" 1000 "K" 1000 "M" 1000000 "G" 1000000000 "T" 1000000000000 "P" 1000000000000000 -}}
{{- mul $n (index $m $u | int64) | int64 -}}
{{- end -}}

{{- /*
gameplane.labels intentionally omits app.kubernetes.io/name so each
resource can set its own (e.g. "gameplane-api", "gameplane-operator")
without colliding with Deployment selectors.
*/}}
{{- define "gameplane.labels" -}}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- /*
gameplane.liveCluster renders "true" when templates are rendered against a live
API server (helm install/upgrade, --dry-run=server) and nothing when rendered
offline (helm template, client dry-run), where lookup always returns empty.
kube-system exists on every cluster, so an empty lookup of it means offline.
*/}}
{{- define "gameplane.liveCluster" -}}
{{- if lookup "v1" "Namespace" "" "kube-system" -}}true{{- end -}}
{{- end -}}

{{- /*
gameplane.mtlsChecksum hashes the rendered mtls.yaml plus the data of any custom
CA or client Secret it references. mtls.yaml does not render those Secrets, so
without them rotating a custom Secret would not roll the API and operator.
*/}}
{{- define "gameplane.mtlsChecksum" -}}
{{- if (.Values.argoCD | default dict).enabled -}}
{{- /* Immutable external Secret names are the rotation inputs available to an offline renderer. */ -}}
{{- list .Values.api.agentMTLS.caSecretRef.name .Values.api.agentMTLS.clientCertRef.name | toJson | sha256sum -}}
{{- else -}}
{{- $parts := list (include (print .Template.BasePath "/mtls.yaml") .) -}}
{{- $m := .Values.api.agentMTLS -}}
{{- range $name := list ($m.caSecretRef.name | default "") ($m.clientCertRef.name | default "") -}}
{{- if and $name (ne $name "gameplane-agent-ca") (ne $name "gameplane-agent-client") -}}
{{- $s := lookup "v1" "Secret" $.Release.Namespace $name -}}
{{- $parts = append $parts (toJson (($s).data | default dict)) -}}
{{- end -}}
{{- end -}}
{{- join "\n---\n" $parts | sha256sum -}}
{{- end -}}
{{- end -}}

{{- /* Absent on releases predating optional gateway installs (--reuse-values). */}}
{{- define "gameplane.apiEnabled" -}}
{{- if hasKey .Values.api "enabled" -}}
{{- .Values.api.enabled -}}
{{- else -}}
true
{{- end -}}
{{- end -}}

{{- /* Preserve the combined default when upgrading with --reuse-values. */}}
{{- define "gameplane.operatorEnabled" -}}
{{- if hasKey .Values.operator "enabled" -}}
{{- .Values.operator.enabled -}}
{{- else -}}
true
{{- end -}}
{{- end -}}

{{- /* Shared PodSpec placement fields; absent keys preserve older reuse-values. */ -}}
{{- define "gameplane.placement" -}}
{{- range $key := list "nodeSelector" "tolerations" "affinity" "topologySpreadConstraints" "priorityClassName" -}}
{{- with index $ $key }}
{{ $key }}: {{ toYaml . | nindent 2 }}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* Complete auxiliary overrides; empty objects must not become defaults. */ -}}
{{- define "gameplane.auxiliaryResourceArgs" -}}
{{- range $name := list "agent" "sentinel" "tunnel" "backup" -}}
{{- $key := printf "%sResources" $name -}}
{{- $value := index $ $key -}}
{{- if and (hasKey $ $key) (not (kindIs "invalid" $value)) -}}
{{- if not (kindIs "map" $value) -}}
{{- fail (printf "operator.%s must be a resources object or null" $key) -}}
{{- end }}
- {{ printf "--%s-resources=%s" $name (toJson $value) | quote }}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* Resolve new diagnostics defaults for upgrades using older reuse-values.
mergeOverwrite preserves explicit zero/empty values so validation can reject them. */ -}}
{{- define "gameplane.nodeDiagnostics" -}}
{{- $configured := (.Values.capture | default dict).nodeDiagnostics | default dict -}}
{{- mergeOverwrite (dict "enabled" false "namespace" "gameplane-diagnostics" "maxCaptures" 10 "storageQuota" "10Gi" "storageClass" "") $configured | toJson -}}
{{- end -}}

{{- /* Validate every namespace before it can reach RBAC or cache flags. */}}
{{- define "gameplane.namespace" -}}
{{- if or (not (kindIs "string" .)) (gt (len (toString .)) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" (toString .))) -}}
{{- fail "operator Secret scope requires explicit DNS-label namespace names (1-63 lowercase letters, digits or hyphens)" -}}
{{- end -}}
{{- . -}}
{{- end -}}

{{- define "gameplane.operatorGameNamespaces" -}}
{{- $namespaces := list (include "gameplane.namespace" .Values.gamesNamespace) -}}
{{- range (.Values.operator.gameNamespaces | default list) -}}
{{- $namespaces = append $namespaces (include "gameplane.namespace" .) -}}
{{- end -}}
{{- uniq $namespaces | toJson -}}
{{- end -}}

{{- /* helm upgrade --reuse-values can omit a values map introduced by a
new chart. Preserve the privileges and watch behavior of that installation. */ -}}
{{- define "gameplane.nativeRBAC" -}}
{{- $defaults := dict "catalogAdmin" true "remoteClusters" true "gameSecretManagement" true "podAttach" true "operatorStopAttach" true "snapshotContentReclamation" true "runtimeSecretNames" (list) "backupDestinationNames" (list) "additionalAPIGameNamespaces" (list) -}}
{{- $overrides := dict -}}
{{- if hasKey .Values "nativeRBAC" }}{{ $overrides = .Values.nativeRBAC }}{{ end -}}
{{- if not (kindIs "map" $overrides) }}{{ fail "nativeRBAC must be a map" }}{{ end -}}
{{- range $key := keys $overrides -}}
{{- if not (hasKey $defaults $key) }}{{ fail (printf "unknown nativeRBAC capability %q" $key) }}{{ end -}}
{{- end -}}
{{- $config := mergeOverwrite $defaults $overrides -}}
{{- range $key := list "catalogAdmin" "remoteClusters" "gameSecretManagement" "podAttach" "operatorStopAttach" "snapshotContentReclamation" -}}
{{- if not (kindIs "bool" (index $config $key)) }}{{ fail (printf "nativeRBAC.%s must be a boolean" $key) }}{{ end -}}
{{- end -}}
{{- range $key := list "additionalAPIGameNamespaces" "runtimeSecretNames" "backupDestinationNames" -}}
{{- if not (kindIs "slice" (index $config $key)) }}{{ fail (printf "nativeRBAC.%s must be a list" $key) }}{{ end -}}
{{- end -}}
{{- $config | toJson -}}
{{- end -}}

{{- /* Both native components resolve remote-cluster credentials here. Keep
the existing operator override for installations with a dedicated namespace. */ -}}
{{- define "gameplane.credentialsNamespace" -}}
{{- $generated := printf "%s-credentials" .Release.Namespace -}}
{{- if gt (len $generated) 63 -}}
{{- $generated = printf "%s-credentials-%s" (trunc 38 .Release.Namespace | trimSuffix "-") (sha256sum .Release.Namespace | trunc 12) -}}
{{- end -}}
{{- include "gameplane.namespace" (.Values.api.credentialsNamespace | default .Values.operator.controlPlaneNamespace | default $generated) -}}
{{- end -}}

{{- define "gameplane.operatorClusterCredentialsNamespace" -}}
{{- if and (eq (include "gameplane.apiEnabled" .) "true") (not .Values.api.standalone) -}}
{{- include "gameplane.credentialsNamespace" . -}}
{{- else -}}
{{- .Values.operator.controlPlaneNamespace | default .Release.Namespace -}}
{{- end -}}
{{- end -}}

{{- define "gameplane.operatorSecretNamespaces" -}}
{{- $rbac := include "gameplane.nativeRBAC" . | fromJson -}}
{{- $namespaces := include "gameplane.operatorGameNamespaces" . | fromJsonArray -}}
{{- if $rbac.remoteClusters -}}
{{- $namespaces = append $namespaces (include "gameplane.operatorClusterCredentialsNamespace" .) -}}
{{- end -}}
{{- range list (.Values.operator.agentCASecretNamespace | default .Release.Namespace) (.Values.operator.moduleNamespace | default .Release.Namespace) -}}
{{- $namespaces = append $namespaces (include "gameplane.namespace" .) -}}
{{- end -}}
{{- uniq $namespaces | toJson -}}
{{- end -}}

{{- /*
gameplane.apiServerEgressPeers renders the NetworkPolicy `to:` peers of the
agent and sentinel apiserver egress rules. An explicit
networkPolicies.apiServerCIDRs list wins. Otherwise it renders the RFC1918 +
link-local fallback plus every address the live cluster reports for the
`kubernetes` Service: its ClusterIPs and its EndpointSlice endpoint addresses.
On k3s and kubeadm single-node installs that endpoint is the node's own IP,
which is often public and outside the fallback; without it heartbeats time
out and every server stays "Starting". Offline renders (helm template, client
dry-run) get empty lookups and keep the plain fallback. Addresses are read at
install/upgrade time, so re-run helm upgrade if the API endpoint moves.
*/}}
{{- define "gameplane.apiServerEgressPeers" -}}
{{- $cidrs := .Values.networkPolicies.apiServerCIDRs | default (list) -}}
{{- if not $cidrs -}}
{{- $cidrs = list "10.0.0.0/8" "172.16.0.0/12" "192.168.0.0/16" "169.254.0.0/16" -}}
{{- $addrs := list -}}
{{- $svc := lookup "v1" "Service" "default" "kubernetes" -}}
{{- range (dig "spec" "clusterIPs" (list) $svc) -}}
{{- $addrs = append $addrs . -}}
{{- end -}}
{{- $slices := lookup "discovery.k8s.io/v1" "EndpointSlice" "default" "" -}}
{{- range (dig "items" (list) $slices) -}}
{{- if eq (dig "metadata" "labels" "kubernetes.io/service-name" "" .) "kubernetes" -}}
{{- range (dig "endpoints" (list) .) -}}
{{- range (dig "addresses" (list) .) -}}
{{- $addrs = append $addrs . -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- range $addrs -}}
{{- if contains ":" . -}}
{{- $cidrs = append $cidrs (printf "%s/128" .) -}}
{{- else -}}
{{- $cidrs = append $cidrs (printf "%s/32" .) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- range (uniq $cidrs) }}
- ipBlock: { cidr: {{ . | quote }} }
{{- end -}}
{{- end -}}

{{- /*
CiliumNetworkPolicy granting the kube-apiserver entity, next to the ipBlock rule
from gameplane.apiServerEgressPeers. Cilium does not match node addresses against
an ipBlock (policyCIDRMatchMode is empty by default), so on a cluster whose API
server runs on a node the ipBlock rule alone admits nothing. Renders nothing
unless networkPolicies.ciliumPolicies asks for it. Takes root, name, namespace
and selector.
*/ -}}
{{- define "gameplane.ciliumAPIServerPolicy" -}}
{{- /* Absent after --reuse-values from an older release. A plain false must fail, not mean auto. */ -}}
{{- $mode := .root.Values.networkPolicies.ciliumPolicies -}}
{{- if kindIs "invalid" $mode }}{{ $mode = "auto" }}{{ end -}}
{{- $mode = toString $mode -}}
{{- if not (has $mode (list "auto" "always" "never")) -}}
{{- fail (printf "networkPolicies.ciliumPolicies must be auto, always or never (got %q)" $mode) -}}
{{- end -}}
{{- if or (eq $mode "always") (and (eq $mode "auto") (.root.Capabilities.APIVersions.Has "cilium.io/v2/CiliumNetworkPolicy")) }}
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: {{ .name }}
  namespace: {{ .namespace }}
  labels: {{- include "gameplane.labels" .root | nindent 4 }}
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

{{- /*
Extra NetworkPolicy peers (networkPolicies.<key>.peerSelectors) as a JSON list.
Both selectors must be present and not empty, so an entry can never admit a whole
namespace or the whole cluster by accident.
*/ -}}
{{- define "gameplane.peerSelectors" -}}
{{- $key := .key -}}
{{- range .peers -}}
{{- $peer := . -}}
{{- if or (not (kindIs "map" $peer)) (ne (len $peer) 2) -}}
{{- fail (printf "each networkPolicies.%s.peerSelectors entry requires exactly namespaceSelector and podSelector" $key) -}}
{{- end -}}
{{- range list "namespaceSelector" "podSelector" -}}
{{- $selector := index $peer . | default dict -}}
{{- if not (or $selector.matchLabels $selector.matchExpressions) -}}
{{- fail (printf "each networkPolicies.%s.peerSelectors entry requires a namespaceSelector and a podSelector that are not empty" $key) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- .peers | default list | toJson -}}
{{- end -}}

{{- /*
"true" when the crds.autoApply hook Job runs (and so installs the CRDs and
applies the chart's ModuleSources), otherwise empty.
*/ -}}
{{- define "gameplane.crdHookEnabled" -}}
{{- if and (not .Values.api.standalone) .Values.crds.autoApply.enabled -}}
true
{{- end -}}
{{- end -}}

{{/*
gameplane.auditWebhookAuthRef returns "name/key" of the Secret holding the
audit webhook Authorization value, or "" when none applies. An explicit
api.audit.webhook.authSecretRef wins; otherwise, when the bundled syslog bridge
is the auto-wired sink, the chart-generated gameplane-audit-syslog-bridge-token
Secret is used so the bridge never runs without inbound authentication.
*/}}
{{- define "gameplane.auditWebhookAuthRef" -}}
{{- $w := .Values.api.audit.webhook -}}
{{- if $w.authSecretRef.name -}}
{{- printf "%s/%s" $w.authSecretRef.name $w.authSecretRef.key -}}
{{- else if and $w.syslogBridge.enabled (not $w.url) -}}
gameplane-audit-syslog-bridge-token/token
{{- end -}}
{{- end -}}

{{- /*
Presence records of the add-on charts (spec 058). Each add-on renders the
ConfigMap gameplane-addon-<name>; mounting it as an optional volume lets a
part see an add-on appear, change or go without access to Kubernetes, which a
standalone panel does not have. Both take a list of add-on names.
No subPath: the kubelet only updates whole volumes.
*/ -}}
{{- define "gameplane.addonMounts" -}}
{{- range . }}
- { name: addon-{{ . }}, mountPath: /etc/gameplane/addons/{{ . }}, readOnly: true }
{{- end -}}
{{- end -}}

{{- define "gameplane.addonVolumes" -}}
{{- range . }}
- name: addon-{{ . }}
  configMap: { name: gameplane-addon-{{ . }}, optional: true }
{{- end -}}
{{- end -}}
