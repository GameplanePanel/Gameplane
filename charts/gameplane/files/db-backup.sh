# Backup of the bundled panel database (spec 055). STEP is dump, s3, prune or
# all (dump and prune). Runs under `sh -ceu`.
umask 077
cd /backups
newest() { ls -1 gameplane-*.dump 2>/dev/null | sort | tail -1; }
# Two backups never run at once: every step holds the lock on the volume, so
# one started by hand waits for the nightly one, in its S3 step too. A lock
# left by a job that was killed is taken over after two hours. Only one of
# the jobs that wait can move it away, and it checks what it moved.
id=${HOSTNAME:-job}-$$
name=
end=$(($(date +%s) + 600))
until mkdir .lock 2>/dev/null; do
  if [ -n "$(find .lock -maxdepth 0 -mmin +120 2>/dev/null)" ] && mv -T .lock ".lock.$id" 2>/dev/null; then
    if [ -n "$(find ".lock.$id" -maxdepth 0 -mmin +120 2>/dev/null)" ]; then
      rm -rf ".lock.$id"
    else
      mv -T ".lock.$id" .lock 2>/dev/null || rm -rf ".lock.$id"
    fi
    continue
  fi
  [ "$(date +%s)" -lt "$end" ] || { echo "another backup is still running"; exit 1; }
  sleep 5
done
echo "$id" >.lock/owner
# A failure removes only its own unfinished file, and only its own lock.
trap '[ -z "$name" ] || rm -f "$name.part"; [ "$(cat .lock/owner 2>/dev/null)" != "$id" ] || rm -rf .lock' EXIT
case "$STEP" in dump | all)
  name=gameplane-$(date -u +%Y%m%dT%H%M%SZ).dump
  # The first backup of a new install can start before the database does.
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
    # it fails and the alert on old backups can fire.
    [ -z "$(newest)" ] || { echo "the database is empty but the volume holds backups: restore one, see docs/panel-recovery.md"; exit 1; }
    echo "the panel has no user yet: nothing to back up"
    exit 0
  fi
  pg_dump -d "$DSN" -Fc --no-owner --no-privileges -f "$name.part"
  # A file that cannot be read is not a backup.
  pg_restore --list "$name.part" >/dev/null
  mv "$name.part" "$name"
  # The S3 step sends this file and no other.
  echo "$name" >/tmp/dumped
  echo "backup written: $name"
  ;;
esac
if [ "$STEP" = s3 ]; then
  # Only the file that this job wrote: an older one on the volume must not
  # reach S3 again as a new snapshot.
  [ -s /tmp/dumped ] || { echo "this job wrote no backup: nothing to send"; exit 0; }
  sent=/backups/$(cat /tmp/dumped)
  # Creates the bucket and the repository the first time. It refuses one
  # that exists, and a real fault shows in the backup below.
  restic init >/dev/null 2>&1 || true
  restic backup --host gameplane-db --tag gameplane-db "$sent"
  restic forget --host gameplane-db --tag gameplane-db --group-by host,tags --keep-within "${KEEP_DAYS}d" --prune
fi
case "$STEP" in prune | all)
  # Never the newest backup, whatever its age.
  find . -maxdepth 1 \( -name 'gameplane-*.dump' -o -name 'before-restore-*.dump' \) \
    -mmin "+$((KEEP_DAYS * 1440))" ! -name "$(newest)" -delete
  # A job that was killed leaves its unfinished file behind. No job runs for
  # a day, so an older one belongs to no job.
  find . -maxdepth 1 -name '*.dump.part' -mmin +1440 -delete
  ls -l
  ;;
esac
