{{- /*
gameplane-lib.liveCluster renders "true" when the chart is rendered against a
live API server and nothing offline (helm template, client dry-run), where
lookup always returns empty. kube-system exists on every cluster.
*/ -}}
{{- define "gameplane-lib.liveCluster" -}}
{{- if lookup "v1" "Namespace" "" "kube-system" -}}true{{- end -}}
{{- end -}}

{{- /* The command that installs this chart the supported way. */ -}}
{{- define "gameplane-lib.installCommand" -}}
{{- printf "helm install %s oci://ghcr.io/gameplanepanel/charts/%s --version %s -n <namespace of the gameplane release>" .Chart.Name .Chart.Name .Chart.Version -}}
{{- end -}}

{{- /*
gameplane-lib.install returns, as JSON, what the main install published in its
install record (ConfigMap gameplane-install): version, gamesNamespaces,
protectedNamespaces (comma-separated, never empty on a live cluster),
networkPolicies, apiEnabled, operatorEnabled, standalone, captureEnabled,
imageRegistry, imageTag, imagePullSecrets (comma-separated names), podSecurityVersion, clusterID, databaseInstances ("0" without a
bundled database), databaseBackup, controlPlaneNamespace, the comma-separated
apiServerCIDRs, kubeletCIDRs and privateCIDRs, ciliumPolicies, and "found".
Booleans are real booleans. On a live cluster the record is read from the
release namespace; offline the main.* values stand in for it.
*/ -}}
{{- define "gameplane-lib.install" -}}
{{- $main := .Values.main | default dict -}}
{{- $image := .Values.image | default dict -}}
{{- $out := dict "found" false -}}
{{- $texts := list "protectedNamespaces" "controlPlaneNamespace" "apiServerCIDRs" "kubeletCIDRs" "privateCIDRs" "ciliumPolicies" -}}
{{- if include "gameplane-lib.liveCluster" . -}}
{{- $record := lookup "v1" "ConfigMap" .Release.Namespace "gameplane-install" -}}
{{- if $record -}}
{{- $data := $record.data | default dict -}}
{{- $out = dict "found" true
    "version" (get $data "version" | default "")
    "gamesNamespaces" (get $data "gamesNamespaces" | default "")
    "networkPolicies" (eq (get $data "networkPolicies" | default "") "true")
    "apiEnabled" (eq (get $data "apiEnabled" | default "") "true")
    "operatorEnabled" (eq (get $data "operatorEnabled" | default "") "true")
    "standalone" (eq (get $data "standalone" | default "") "true")
    "captureEnabled" (eq (get $data "captureEnabled" | default "") "true")
    "imageRegistry" (get $data "imageRegistry" | default "")
    "imageTag" (get $data "imageTag" | default "")
    "imagePullSecrets" (get $data "imagePullSecrets" | default "")
    "podSecurityVersion" (get $data "podSecurityVersion" | default "")
    "clusterID" (get $data "clusterID" | default "")
    "databaseInstances" (get $data "databaseInstances" | default "0")
    "databaseBackup" (eq (get $data "databaseBackup" | default "") "true") -}}
{{- range $key := $texts -}}{{- $_ := set $out $key (get $data $key | default "") -}}{{- end -}}
{{- end -}}
{{- else -}}
{{- $out = dict "found" true "offline" true
    "version" (get $main "version" | default "" | toString)
    "gamesNamespaces" (get $main "gamesNamespaces" | default "" | toString)
    "networkPolicies" (eq (get $main "networkPolicies" | toString) "true")
    "apiEnabled" (eq (get $main "apiEnabled" | toString) "true")
    "operatorEnabled" (eq (get $main "operatorEnabled" | toString) "true")
    "standalone" (eq (get $main "standalone" | toString) "true")
    "captureEnabled" (eq (get $main "captureEnabled" | toString) "true")
    "imageRegistry" (get $image "registry" | default "")
    "imageTag" (get $image "tag" | default "")
    "imagePullSecrets" ""
    "podSecurityVersion" (get $main "podSecurityVersion" | default "" | toString)
    "clusterID" (.Values.clusterID | default "" | toString)
    "databaseInstances" (get $main "databaseInstances" | default 0 | int | toString)
    "databaseBackup" (eq (get $main "databaseBackup" | toString) "true") -}}
{{- range $key := $texts -}}{{- $_ := set $out $key (get $main $key | default "" | toString) -}}{{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{- /*
gameplane-lib.preflight stops the render when the add-on cannot work with the
main install (rules 2 and 3 of specs/058-split-helm-chart/contracts/charts.md).
Takes (dict "root" <root context> "requires" <list>), where requires may hold
"apiEnabled", "operatorEnabled" and "notStandalone". It renders nothing.
*/ -}}
{{- define "gameplane-lib.preflight" -}}
{{- $root := .root -}}
{{- $requires := .requires | default list -}}
{{- $chart := $root.Chart.Name -}}
{{- $command := include "gameplane-lib.installCommand" $root -}}
{{- range $requires -}}
{{- if not (has . (list "apiEnabled" "operatorEnabled" "notStandalone")) -}}
{{- fail (printf "%s: unknown preflight requirement %q" $chart .) -}}
{{- end -}}
{{- end -}}
{{- if ne $root.Release.Name $chart -}}
{{- fail (printf "%s must be installed under the release name %q, not %q: the main install finds its add-ons and hands objects over to them by that name. Run: %s" $chart $chart $root.Release.Name $command) -}}
{{- end -}}
{{- $install := include "gameplane-lib.install" $root | fromJson -}}
{{- if not $install.found -}}
{{- fail (printf "%s: no Gameplane install found in namespace %q (ConfigMap gameplane-install is missing). Install or upgrade the main chart first, and install this chart in the same namespace. Run: %s" $chart $root.Release.Namespace $command) -}}
{{- end -}}
{{- if $install.offline -}}
{{- $main := $root.Values.main | default dict -}}
{{- $missing := list -}}
{{- range $key := list "version" "gamesNamespaces" -}}
{{- if not (get $main $key) -}}{{- $missing = append $missing (printf "main.%s" $key) -}}{{- end -}}
{{- end -}}
{{- range $key := list "networkPolicies" "apiEnabled" "operatorEnabled" "standalone" -}}
{{- if not (kindIs "bool" (get $main $key)) -}}{{- $missing = append $missing (printf "main.%s" $key) -}}{{- end -}}
{{- end -}}
{{- if $missing -}}
{{- fail (printf "%s: a render without a cluster (helm template, Argo CD) cannot read the main install, so these values must describe it: %s. They are the keys of the ConfigMap gameplane-install in the namespace of the gameplane release." $chart (join ", " $missing)) -}}
{{- end -}}
{{- end -}}
{{- $own := regexFind "^[0-9]+\\.[0-9]+" $root.Chart.Version -}}
{{- $theirs := regexFind "^[0-9]+\\.[0-9]+" ($install.version | trimPrefix "v") -}}
{{- if or (not $theirs) (ne $own $theirs) -}}
{{- fail (printf "%s %s does not match the Gameplane install, which is at version %q: an add-on must have the same minor version as the main chart. Run: helm upgrade --install %s oci://ghcr.io/gameplanepanel/charts/%s --version %s -n %s" $chart $root.Chart.Version $install.version $chart $chart ($install.version | default "<version of the gameplane release>") $root.Release.Namespace) -}}
{{- end -}}
{{- /* The main chart goes first: an add-on may count on something that only its own release of the main chart has. */ -}}
{{- if gt ((semver $root.Chart.Version).Compare (semver ($install.version | trimPrefix "v"))) 0 -}}
{{- fail (printf "%s %s is newer than the Gameplane install, which is at version %q. Upgrade the main chart first, then run this command again." $chart $root.Chart.Version $install.version) -}}
{{- end -}}
{{- if and (has "apiEnabled" $requires) (not $install.apiEnabled) -}}
{{- fail (printf "%s needs the Gameplane API, and this install runs without it (api.enabled=false). Install it on the cluster that runs the panel." $chart) -}}
{{- end -}}
{{- if and (has "operatorEnabled" $requires) (not $install.operatorEnabled) -}}
{{- fail (printf "%s needs the Gameplane operator, and this install runs without it (operator.enabled=false)." $chart) -}}
{{- end -}}
{{- if and (has "notStandalone" $requires) $install.standalone -}}
{{- fail (printf "%s cannot run with a standalone panel (api.standalone=true): the panel's cluster has no game servers for it to work on. Install it on a cluster that runs the operator." $chart) -}}
{{- end -}}
{{- end -}}
