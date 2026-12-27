# Contract: backup and restore

Both jobs run the database's own PostgreSQL image as user 26, with a read-only root filesystem, no capabilities and no Kubernetes token.

## Backup job (`gameplane-db-backup`)

1. Delete local files older than `keepDays`, never the newest backup, and unfinished files and notes of killed jobs older than a day. This comes first so that a full volume gets room again, and it never waits for S3.
2. Write a dump to `<name>.part`.
3. Read the whole file back (`pg_restore` to `/dev/null`). Its table of contents alone would accept a file that was cut short. A file that cannot be read to its end fails the job and is removed.
4. Rename it to its final name.
5. If S3 is set: send the file that this job wrote, and no other, with restic and remove snapshots older than `keepDays`. A job that wrote no file sends nothing and removes no snapshot. A second try of the same job (it is named by the job's UID in a note on the volume) sends the file of the first try and writes no other, so retries during an S3 outage do not fill the volume. It reads that file to its end again first: one that can no longer be read is removed and a new backup is written and sent.

A database without a user writes no file. The job then succeeds only when neither the volume nor, with S3 set, the S3 repository holds a backup (a new install). It fails when one of them holds one (the database was created again and not restored), and when S3 cannot be asked. One exception: the job `gameplane-db-first-backup`, which the release starts itself, succeeds when S3 holds a backup and says in its log to restore one. It runs before anyone can restore, and its failure would fail `helm upgrade --wait` in the middle of a recovery. The daily job still fails, and only the daily job counts for the alert on old backups. So a good daily run always means a new file that was read back, sent to S3 when S3 is set, or an install that never had a user. A failed job deletes no backup.

One lock on the backup volume (`db-lock.sh`, in front of both scripts) is held by every step of a backup job and by the restore step: a backup, its S3 step, the cleanup and a restore never run at once, also when started by hand. A job waits ten minutes for the lock and then fails. A lock left by a killed job is taken over after two hours, by one of the waiting jobs only, and a job never removes a lock that is not its own. A job that is stopped (SIGTERM) stops its running command at once and gives its lock back. No job has a Kubernetes token. The panel keeps running during a backup.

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

1. Take the lock of the backup volume (see above).
2. Stop if the file is missing or cannot be read to its end, or if the panel is still connected. The whole SQL script is written to a file and checked before the database is touched.
3. Save the current content to `before-restore-<time>.dump.part`, read it back to its end and rename it. Without room for it the restore does not start.
4. In one transaction, remove everything and load the script. An error, or a stop of the job, leaves the database as it was.

## Documented procedure

The same for all cases, as separate steps in `docs/panel-recovery.md`, in this order. A step that fails leaves the panel stopped.

1. Only when the database or the cluster is gone: the usual `helm upgrade --install`, which creates an empty database. A standalone panel needs its encryption key back first.
2. Stop the panel and restore. The number of panel Pods is first noted in the annotation `gameplane.local/replicas-before-restore` of the Deployment, only when it is not there yet, so that a second run keeps the original number. This step does not start the panel.
3. End every sign-in that the backup brought back: sessions, API tokens, share links, personal MCP tokens and SFTP sessions, in one statement that allows for a backup without the last two tables.
4. Review accounts and grants; remove those that must not be back.
5. Start the panel with the noted number of Pods, then remove the annotation.

Rules: a dump from an older Gameplane is accepted, and the API migrates it at start. A dump from a newer Gameplane is not supported. CI runs the commands as they stand in the documentation.

## Moving to a new PostgreSQL major version

1. Run a backup by hand and check that it completed.
2. Set `api.db.bundled.postgresVersion` and upgrade. The panel is away for about two minutes.
3. Run `ANALYZE` with the documented command.

If it fails before the new version runs, set the old version again. Afterwards: delete the database on purpose, set the old version, and restore.
