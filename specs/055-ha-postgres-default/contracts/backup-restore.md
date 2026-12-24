# Contract: backup and restore

Both jobs run the database's own PostgreSQL image as user 26, with a read-only root filesystem, no capabilities and no Kubernetes token.

## Backup job (`gameplane-db-backup`)

1. Write a dump to `<name>.part`.
2. Read its table of contents. A file that cannot be read fails the job.
3. Rename it to its final name.
4. If S3 is set: send the file that this job wrote, and no other, with restic and remove snapshots older than `keepDays`. A job that wrote no file sends nothing and removes no snapshot.
5. Delete local files older than `keepDays`, never the newest. An unfinished file that a killed job left behind goes after a day.

A database without a user writes no file: the job succeeds when the volume holds no backup yet (a new install), and fails when it holds one (the database was created again and not restored), so that a good run always means a new, checked file or an install that never had a user. A failed job deletes nothing that was there before. Two backups never run at once: every step of a backup job (dump, S3, prune) holds a lock on the backup volume, so a second job, also one started by hand, waits for the first. A lock left by a killed job is taken over after two hours. The panel keeps running.

By hand, at any time:

```sh
kubectl -n gameplane-system create job --from=cronjob/gameplane-db-backup db-backup-now
```

## Restore job (`gameplane-db-restore`)

Suspended, so it runs only when an admin creates a job from it.

| Input | Meaning |
|---|---|
| `BACKUP` empty | the newest `gameplane-*.dump` on the volume |
| `BACKUP=<file name>` | that file |
| `BACKUP=s3:latest` or `s3:<snapshot>` | from S3 |

1. Stop if the file is missing, or if the panel is still connected.
2. Save the current content to `before-restore-<time>.dump`.
3. Write the whole SQL script to a file and check that it is complete, before the database is touched. Then, in one transaction, remove everything and load it. An error leaves the database as it was.

## Documented procedure

The same for all cases. The first line is needed only when the database or the cluster is gone.

```sh
helm upgrade --install gameplane <chart> -n gameplane-system -f values.yaml   # creates an empty database
kubectl -n gameplane-system scale deployment/gameplane-api --replicas=0
kubectl -n gameplane-system create job --from=cronjob/gameplane-db-restore db-restore
kubectl -n gameplane-system wait --for=condition=complete job/db-restore --timeout=10m
kubectl -n gameplane-system scale deployment/gameplane-api --replicas=1
```

Then the existing steps of `docs/panel-recovery.md` for ending old sessions and links. A standalone panel needs its encryption key back first.

Rules: a dump from an older Gameplane is accepted, and the API migrates it at start. A dump from a newer Gameplane is not supported. CI runs the commands as they stand in the documentation.

## Moving to a new PostgreSQL major version

1. Run a backup by hand and check that it completed.
2. Set `api.db.bundled.postgresVersion` and upgrade. The panel is away for about two minutes.
3. Run `ANALYZE` with the documented command.

If it fails before the new version runs, set the old version again. Afterwards: delete the database on purpose, set the old version, and restore.
