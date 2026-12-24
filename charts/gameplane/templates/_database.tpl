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
{{- $backup := $b.backup | default dict -}}
{{- $keepDays := 7 -}}
{{- if hasKey $backup "keepDays" -}}
{{- if not (regexMatch "^[1-9][0-9]*$" (toString $backup.keepDays)) -}}
{{- fail "api.db.bundled.backup.keepDays must be a whole number, 1 or more" -}}
{{- end -}}
{{- $keepDays = int $backup.keepDays -}}
{{- end -}}
{{- dict
  "backup" (dict
    "enabled" (ne (toString $backup.enabled) "false")
    "schedule" ($backup.schedule | default "17 3 * * *")
    "keepDays" $keepDays
    "size" (($backup.storage | default dict).size | default "2Gi")
    "storageClassName" (($backup.storage | default dict).storageClassName | default "")
    "s3Secret" (($backup.s3 | default dict).existingSecret | default ""))
  "instances" $instances
  "postgresVersion" (toString ($b.postgresVersion | default ""))
  "storageSize" ($storage.size | default "4Gi")
  "storageClassName" ($storage.storageClassName | default "")
  "resources" ($b.resources | default (dict "requests" (dict "cpu" "100m" "memory" "128Mi") "limits" (dict "memory" "512Mi")))
  "nodeSelector" ($b.nodeSelector | default dict)
  "tolerations" ($b.tolerations | default list)
  "operatorNamespace" ($b.operatorNamespace | default "cnpg-system")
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

{{- /*
gameplane.databaseMajor is the PostgreSQL major version of the bundled
database: the one asked for, else the one of the database that exists (a newer
chart default must never move it), else the chart's default. A version lower
than the one the data is on stops the render. That is the version
CloudNativePG reports for the data directory, not the one last asked for: a
move that failed before the new version ran is undone by asking for the old
version again.
*/ -}}
{{- define "gameplane.databaseMajor" -}}
{{- $asked := (include "gameplane.databaseBundled" . | fromJson).postgresVersion -}}
{{- $live := "" -}}
{{- $data := 0 -}}
{{- if .Capabilities.APIVersions.Has "postgresql.cnpg.io/v1" -}}
{{- $cluster := lookup "postgresql.cnpg.io/v1" "Cluster" .Release.Namespace "gameplane-db" | default dict -}}
{{- $live = dig "metadata" "annotations" "gameplane.local/postgres-major" "" $cluster -}}
{{- $data = dig "status" "pgDataImageInfo" "majorVersion" 0 $cluster | int -}}
{{- end -}}
{{- /* Until CloudNativePG has reported it, the version last asked for stands in. */ -}}
{{- $floor := $data | default (int $live) -}}
{{- $major := $asked | default $live | default (include "gameplane.databaseDefaultMajor" .) -}}
{{- $images := include "gameplane.databaseImages" . | fromJson -}}
{{- if not (hasKey $images $major) -}}
{{- fail (printf "api.db.bundled.postgresVersion %q is not supported. Supported: %s" $major (keys $images | sortAlpha | join ", ")) -}}
{{- end -}}
{{- if and $floor (lt (int $major) $floor) -}}
{{- fail (printf "api.db.bundled.postgresVersion %s is lower than the PostgreSQL %d the database runs, and PostgreSQL cannot go back. Set %d, or restore a backup into a new database on the old version." $major $floor $floor) -}}
{{- end -}}
{{- $major -}}
{{- end -}}

{{- /*
gameplane.databaseScraped is "true" when Prometheus can read the metrics of
the bundled database: monitors are on and either the namespace of Prometheus
is named, which opens port 9187 to it, or the administrator brings the scrape
policies. Without one of them the port stays closed, so the PodMonitor and the
alerts that read those metrics are left out instead of raising a false alarm.
*/ -}}
{{- define "gameplane.databaseScraped" -}}
{{- $m := .Values.serviceMonitors -}}
{{- if and $m.enabled (or $m.scrapeNamespaceSelector $m.externallyManagedPolicy) -}}true{{- end -}}
{{- end -}}
