# Restore of the bundled panel database (spec 055), after db-lock.sh. BACKUP
# is empty (the newest backup on the volume), a file name on the volume, or
# s3:latest or s3:<snapshot>. STEP=fetch gets the file from S3. Runs under
# `sh -ceu`.
umask 077
if [ "$STEP" = fetch ]; then
  case "${BACKUP:-}" in s3:*)
    run restic restore "${BACKUP#s3:}" --host gameplane-db --tag gameplane-db --target /tmp/s3
    ;;
  esac
  exit 0
fi
# No backup, cleanup of old files or second restore runs meanwhile.
safety=
lock
trap '[ -z "$safety" ] || rm -f "$safety.part"; unlock' EXIT
case "${BACKUP:-}" in
s3:*) file=$(ls -1 /tmp/s3/backups/gameplane-*.dump 2>/dev/null | sort | tail -1) ;;
*/*) echo "BACKUP is the name of a file on the backup volume, without a path"; exit 1 ;;
'') file=$(ls -1 /backups/gameplane-*.dump 2>/dev/null | sort | tail -1) ;;
*) file=/backups/$BACKUP ;;
esac
[ -n "$file" ] && [ -f "$file" ] || { echo "no backup file: ${file:-none found}"; exit 1; }
# Everything that can fail without touching the database comes first.
run pg_restore --no-owner --no-privileges -f /tmp/dump.sql "$file"
# The whole script is written and checked before the database is touched: a
# step that fails here must not leave a script that only empties the database.
{
  echo 'drop schema public cascade; create schema public;'
  grep -v '^CREATE SCHEMA public;' /tmp/dump.sql
} >/tmp/restore.sql
grep -q '^-- PostgreSQL database dump complete' /tmp/restore.sql || { echo "the backup file is not complete: $file"; exit 1; }
skipped=$(grep -c '^CREATE SCHEMA public;' /tmp/dump.sql || true)
[ "$(wc -l </tmp/restore.sql)" -eq "$(($(wc -l </tmp/dump.sql) + 1 - skipped))" ] || { echo "the restore script is not complete"; exit 1; }
rm -f /tmp/dump.sql
# A database that was just created again may still be starting.
end=$(($(date +%s) + 300))
until psql "$DSN" -Atc 'select 1' >/dev/null 2>&1; do
  [ "$(date +%s)" -lt "$end" ] || { echo "the database does not answer"; exit 1; }
  sleep 5
done
others=$(psql "$DSN" -Atc "select count(*) from pg_stat_activity where datname = current_database() and usename = current_user and pid <> pg_backend_pid()")
[ "$others" = 0 ] || { echo "the panel is still connected: stop it first"; exit 1; }
# What the database holds now is saved first, and read back to its end like
# every backup. Without room for it the restore does not start.
safety=/backups/before-restore-$(date -u +%Y%m%dT%H%M%SZ).dump
run pg_dump -d "$DSN" -Fc --no-owner --no-privileges -f "$safety.part" || {
  echo "no room to save the database as it is before the restore: remove old before-restore-*.dump files or enlarge the volume, see docs/panel-recovery.md"
  space
  exit 1
}
run pg_restore --no-owner --no-privileges -f /dev/null "$safety.part"
mv "$safety.part" "$safety"
safety=
# One transaction: an error leaves the database as it was.
run psql "$DSN" -q -o /dev/null -v ON_ERROR_STOP=1 -1 -f /tmp/restore.sql
echo "restored $file"
