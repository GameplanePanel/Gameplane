{{- /*
The image rules of the main chart (charts/gameplane/templates/_helpers.tpl),
with the main install's registry and tag as defaults (install record keys
imageRegistry and imageTag).
*/ -}}

{{- /*
A chart rendered from a checkout runs the edge images, as the main chart does.
A main install from a checkout says so with the tag edge in its record.
*/ -}}
{{- define "gameplane-lib.sourceEdge" -}}
{{- $image := .Values.image | default dict -}}
{{- $install := include "gameplane-lib.install" . | fromJson -}}
{{- if and (not $image.tag) (has $install.imageTag (list "" "edge")) (index (.Chart.Annotations | default dict) "gameplane.local/source-checkout") -}}
true
{{- end -}}
{{- end -}}

{{- define "gameplane-lib.imageTag" -}}
{{- $image := .Values.image | default dict -}}
{{- $install := include "gameplane-lib.install" . | fromJson -}}
{{- if include "gameplane-lib.sourceEdge" . -}}edge
{{- else -}}{{ $image.tag | default $install.imageTag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{- define "gameplane-lib.imagePullPolicy" -}}
{{- if include "gameplane-lib.sourceEdge" . -}}Always
{{- else -}}{{ (.Values.image | default dict).pullPolicy | default "IfNotPresent" }}
{{- end -}}
{{- end -}}

{{- define "gameplane-lib.imageRegistry" -}}
{{- $install := include "gameplane-lib.install" . | fromJson -}}
{{- $registry := (.Values.image | default dict).registry | default $install.imageRegistry -}}
{{- if not $registry -}}
{{- fail "image.registry is required for a render without a cluster: set image.registry to the registry of the main install (default ghcr.io/gameplanepanel/gameplane)" -}}
{{- end -}}
{{- $registry -}}
{{- end -}}

{{- /*
gameplane-lib.image renders one first-party image reference. Takes
(list <root context> <component> [<full override>]). A non-empty override
wins. With image.digests.<component> set, the reference is
<registry>/<component>@<digest>; without it, <registry>/<component>:<tag>.
*/ -}}
{{- define "gameplane-lib.image" -}}
{{- $root := index . 0 -}}
{{- $name := index . 1 -}}
{{- $override := "" -}}
{{- if gt (len .) 2 -}}{{- $override = index . 2 | default "" -}}{{- end -}}
{{- if $override -}}
{{- $override -}}
{{- else -}}
{{- $digest := index (($root.Values.image | default dict).digests | default dict) $name | default "" -}}
{{- if $digest -}}
{{- if not (regexMatch "^sha256:[0-9a-f]{64}$" $digest) -}}
{{- fail (printf "image.digests.%s must be sha256:<64 hex characters>, got %q" $name $digest) -}}
{{- end -}}
{{- printf "%s/%s@%s" (include "gameplane-lib.imageRegistry" $root) $name $digest -}}
{{- else -}}
{{- printf "%s/%s:%s" (include "gameplane-lib.imageRegistry" $root) $name (include "gameplane-lib.imageTag" $root) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /*
gameplane-lib.imagePullSecrets is the JSON list for a pod's imagePullSecrets:
the add-on's own image.pullSecrets, or those of the main install, whose
registry the images come from. A render without a cluster has only its own.
*/ -}}
{{- define "gameplane-lib.imagePullSecrets" -}}
{{- $out := (.Values.image | default dict).pullSecrets | default list -}}
{{- if not $out -}}
{{- range splitList "," (include "gameplane-lib.install" . | fromJson).imagePullSecrets -}}
{{- if . -}}{{- $out = append $out (dict "name" .) -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}
