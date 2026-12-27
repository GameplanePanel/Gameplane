# Backup of the bundled panel database (spec 055), after db-lock.sh. STEP is
# all (the cleanup of old files on the volume, then the dump) or s3 (send the
# dump of this job to S3). Runs under `sh -ceu`.
umask 077
cd /backups
newest() { ls -1 gameplane-*.dump 2>/dev/null | sort | tail -1; }
name=
lock
# A failure removes only its own unfinished file, and only its own lock.
trap '[ -z "$name" ] || rm -f "$name.part"; unlock' EXIT
if [ "$STEP" = all ]; then
  # The first backup of a new install can start before the database does. And
  # for the first second or so of every new Pod, some clusters (k3s) refuse
  # what the database's network policy allows.
  end=$(($(date +%s) + ${WAIT:-0}))
  until psql "$DSN" -Atc 'select 1' >/dev/null 2>&1; do
    [ "$(date +%s)" -lt "$end" ] || { echo "the database does not answer"; exit 1; }
    sleep 5
  done
  # A new or just recreated database must not become the newest backup: a
  # restore takes the newest one. Empty means that the panel has not created
  # its tables yet or has no user; a query that fails ends the job.
  tables=$(psql "$DSN" -Atc "select to_regclass('users') is not null")
  users=0
  [ "$tables" != t ] || users=$(psql "$DSN" -Atc 'select count(*) from users')
  if [ "$users" = 0 ]; then
    # Backups of an earlier database on the volume mean that this one was
    # created again and not restored yet. That run is not a good backup, so
    # it fails and the alert on old backups can fire. The S3 step looks for
    # earlier backups there.
    [ -z "$(newest)" ] || { echo "the database is empty but the volume holds backups: restore one, see docs/panel-recovery.md"; exit 1; }
    echo "the panel has no user yet: nothing to back up"
    exit 0
  fi
  # Old files go first: before the new backup, so that a full volume gets
  # room again, and whether or not S3 answers later. Never the newest backup,
  # whatever its age.
  find . -maxdepth 1 \( -name 'gameplane-*.dump' -o -name 'before-restore-*.dump' \) \
    -mmin "+$((KEEP_DAYS * 1440))" ! -name "$(newest)" -delete
  # A job that was killed leaves its unfinished file and its note behind. No
  # job runs for a day, so an older one belongs to no job.
  find . -maxdepth 1 \( -name '*.dump.part' -o -name '.job-*' \) -mmin +1440 -delete
  # A second try of the same job (its S3 step failed) sends the dump of the
  # first try: a new one for every try would fill the volume while S3 is away.
  mark=.job-${JOB:-}
  kept=
  if [ -n "${JOB:-}" ] && [ -s "$mark" ] && [ -f "$(cat "$mark")" ]; then
    kept=$(cat "$mark")
    # It was read to its end when it was written, and is read again now: a
    # file that was damaged since must not reach S3 as a good backup.
    if run pg_restore --no-owner --no-privileges -f /dev/null "$kept"; then
      echo "backup of an earlier try of this job: $kept"
    else
      echo "the backup of an earlier try of this job can no longer be read and is removed: $kept"
      rm -f "$kept" "$mark"
      kept=
    fi
  fi
  if [ -z "$kept" ]; then
    name=gameplane-$(date -u +%Y%m%dT%H%M%SZ).dump
    run pg_dump -d "$DSN" -Fc --no-owner --no-privileges -f "$name.part" || {
      echo "the backup could not be written. If the volume is full, enlarge it or remove files, see docs/panel-recovery.md"
      space
      exit 1
    }
    # A file that cannot be read to its end is not a backup. The list of its
    # contents alone would accept a file that was cut short.
    run pg_restore --no-owner --no-privileges -f /dev/null "$name.part"
    mv "$name.part" "$name"
    kept=$name
    name=
    [ -z "${JOB:-}" ] || echo "$kept" >"$mark"
    echo "backup written: $kept"
  fi
  # The S3 step sends this file and no other.
  echo "$kept" >/tmp/dumped
  space
fi
if [ "$STEP" = s3 ]; then
  if [ ! -s /tmp/dumped ]; then
    # The database is empty and so is the volume. On a new install S3 is
    # empty too. Backups there mean a lost cluster that was not restored
    # yet: that run is not a good backup either.
    # Asking a bucket that does not exist would wait for it for minutes, so
    # the repository is created first, as below. A failure after that means
    # that S3 could not be asked, which is not a good run.
    restic init >/dev/null 2>&1 || true
    found=$(restic snapshots --host gameplane-db --tag gameplane-db --json) || { echo "S3 could not be asked for earlier backups"; exit 1; }
    case "$found" in *'"id"'*)
      # The one job that a release starts itself runs before anyone can
      # restore. Its failure would fail `helm upgrade --wait` in the middle of
      # a recovery, so it only says so. The daily backup still fails.
      if [ "${FIRST:-}" = true ]; then
        echo "the database is empty but S3 holds backups: restore one, see docs/panel-recovery.md. Until then every daily backup fails"
        exit 0
      fi
      echo "the database is empty but S3 holds backups: restore one, see docs/panel-recovery.md"
      exit 1 ;;
    esac
    echo "this job wrote no backup: nothing to send"
    exit 0
  fi
  # Only the file that this job wrote: an older one on the volume must not
  # reach S3 again as a new snapshot.
  sent=/backups/$(cat /tmp/dumped)
  # Creates the bucket and the repository the first time. It refuses one
  # that exists, and a real fault shows in the backup below.
  restic init >/dev/null 2>&1 || true
  run restic backup --host gameplane-db --tag gameplane-db "$sent"
  run restic forget --host gameplane-db --tag gameplane-db --group-by host,tags --keep-within "${KEEP_DAYS}d" --prune
  echo "backup sent to S3: $sent"
fi
