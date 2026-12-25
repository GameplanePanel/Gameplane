{{- /*
gameplane.database decides where the panel keeps its data (spec 055,
contracts/database-choice.md). Every template asks this helper and none reads
.Values.api.db itself. It renders JSON:

  driver   sqlite or postgres
  bundled  true when the chart creates the PostgreSQL database (Cluster
           gameplane-db, run by CloudNativePG)
  secret   Secret that holds the connection string, or empty
  key      key of that Secret
  dsn      connection string passed as a plain value when secret is empty
  reason   why this database was chosen: set

A PostgreSQL driver with no connection of its own (no existingSecret and no
PostgreSQL dsn) selects the bundled database.
*/ -}}
{{- define "gameplane.database" -}}
{{- $v := .Values.api.db | default dict -}}
{{- $driver := $v.driver | default "sqlite" -}}
{{- if not (has $driver (list "sqlite" "postgres")) -}}
{{- fail (printf "api.db.driver must be sqlite or postgres, not %q" (toString $driver)) -}}
{{- end -}}
{{- $secret := $v.existingSecret | default "" -}}
{{- $key := $v.secretKey | default "dsn" -}}
{{- $dsn := $v.dsn | default "file:/data/gameplane.db?_pragma=journal_mode(WAL)" -}}
{{- $bundled := false -}}
{{- if and (eq $driver "postgres") (not $secret) (hasPrefix "file:" $dsn) (eq (include "gameplane.apiEnabled" .) "true") -}}
{{- $bundled = true -}}
{{- $secret = "gameplane-db-app" -}}
{{- $key = "uri" -}}
{{- end -}}
{{- dict "driver" $driver "bundled" $bundled "secret" $secret "key" $key "dsn" $dsn "reason" "set" | toJson -}}
{{- end -}}

{{- /*
gameplane.databaseBundled renders the api.db.bundled settings as JSON, with the
defaults filled in. Values stored by an older release (helm upgrade
--reuse-values) have no bundled block at all.
*/ -}}
{{- define "gameplane.databaseBundled" -}}
{{- $b := (.Values.api.db | default dict).bundled | default dict -}}
{{- $storage := $b.storage | default dict -}}
{{- $instances := 3 -}}
{{- if hasKey $b "instances" -}}
{{- if not (regexMatch "^[1-9][0-9]*$" (toString $b.instances)) -}}
{{- fail "api.db.bundled.instances must be a whole number, 1 or more" -}}
{{- end -}}
{{- $instances = int $b.instances -}}
{{- end -}}
{{- dict
  "instances" $instances
  "postgresVersion" (toString ($b.postgresVersion | default ""))
  "storageSize" ($storage.size | default "4Gi")
  "storageClassName" ($storage.storageClassName | default "")
  "resources" ($b.resources | default (dict "requests" (dict "cpu" "100m" "memory" "128Mi") "limits" (dict "memory" "512Mi")))
  "nodeSelector" ($b.nodeSelector | default dict)
  "tolerations" ($b.tolerations | default list)
  | toJson -}}
{{- end -}}

{{- /*
gameplane.databaseImages maps each PostgreSQL major version the chart supports
to its image, as JSON. CloudNativePG reads the major version from the tag, so
the tag stays next to the digest. Each digest is the multi-platform index
(amd64 and arm64). gameplane.databaseDefaultMajor is the version a new
database gets.
*/ -}}
{{- define "gameplane.databaseImages" -}}
{{- dict
  "17" "ghcr.io/cloudnative-pg/postgresql:17.12-minimal-trixie@sha256:cc034525dd9b064022fdd72fb3653167fcd396e1bcfa0aea5f6185e1ac374b52"
  "18" "ghcr.io/cloudnative-pg/postgresql:18.7-minimal-trixie@sha256:ab3f69f6704b134a409636e74c0f7f6c6550826511687d9ae720ff0488612da0"
  | toJson -}}
{{- end -}}
{{- define "gameplane.databaseDefaultMajor" -}}18{{- end -}}
