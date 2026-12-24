# Contract: chart values

```yaml
api:
  db:
    # "" (default) | sqlite | postgres. See database-choice.md.
    driver: ""
    # Connection for sqlite, or for an own PostgreSQL. Empty: the SQLite default path.
    dsn: ""
    existingSecret: ""
    secretKey: dsn
    # Used only when the panel runs on the bundled database.
    bundled:
      instances: 3
      # "" keeps the version of an existing database and gives a new one the chart's default.
      postgresVersion: ""
      storage: { size: 4Gi, storageClassName: "" }
      resources:
        requests: { cpu: 100m, memory: 128Mi }
        limits: { memory: 512Mi }
      nodeSelector: {}
      tolerations: []
      backup:
        enabled: true
        schedule: "17 3 * * *"
        keepDays: 7
        storage: { size: 2Gi, storageClassName: "" }
        # Secret with RESTIC_REPOSITORY, RESTIC_PASSWORD, AWS_ACCESS_KEY_ID and
        # AWS_SECRET_ACCESS_KEY. Empty: backups stay in the cluster.
        s3: { existingSecret: "" }
```

## Rules

| Rule | Result when broken |
|---|---|
| `driver` is empty, `sqlite` or `postgres` | schema error |
| `existingSecret` is set and `driver` is empty | stop: say which driver |
| `driver: postgres` with neither `existingSecret` nor a PostgreSQL `dsn` | not an error any more: selects the bundled database |
| `instances` is at least 1 | schema error |
| `postgresVersion` is empty or a version the chart has an image for | stop: list the versions |
| `postgresVersion` lower than the version the data is on (CloudNativePG's `status.pgDataImageInfo`) | stop: a move back needs a restore |
| `api.postgresHA.enabled` with the bundled database | allowed; `existingSecret` is then not required |
| `api.enabled: false` | no database is rendered |

## Compatibility

- Values stored by an older release (`driver: sqlite`, `dsn: file:...`) mean what they meant. `helm upgrade --reuse-values` lacks `bundled`, so templates fall back to the defaults above.
- A stored `dsn` that starts with `file:` counts as "no PostgreSQL connection".
- Someone who had `driver: postgres` with no connection had a panel that could not start, so its new meaning breaks nobody.
- Rolling back to an older chart: that chart starts on SQLite unless told otherwise. The documentation gives the values that point it at `gameplane-db-app`.
