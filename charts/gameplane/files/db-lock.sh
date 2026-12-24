# Lock of the backup volume (spec 055), put in front of db-backup.sh and
# db-restore.sh. A backup, its S3 step, the cleanup of old files and a restore
# never run at once: each holds this lock while it works on the volume or on
# the database. A lock left by a job that was killed is taken over after two
# hours; no job runs longer than one. Only one of the jobs that wait can move
# it away, and it checks what it moved.
lock_id=${HOSTNAME:-job}-$$
lock() {
  lock_end=$(($(date +%s) + ${LOCK_WAIT:-600}))
  until mkdir /backups/.lock 2>/dev/null; do
    if [ -n "$(find /backups/.lock -maxdepth 0 -mmin +120 2>/dev/null)" ] && mv -T /backups/.lock "/backups/.lock.$lock_id" 2>/dev/null; then
      if [ -n "$(find "/backups/.lock.$lock_id" -maxdepth 0 -mmin +120 2>/dev/null)" ]; then
        rm -rf "/backups/.lock.$lock_id"
      else
        mv -T "/backups/.lock.$lock_id" /backups/.lock 2>/dev/null || rm -rf "/backups/.lock.$lock_id"
      fi
      continue
    fi
    # No lock and none can be made: the volume refuses the write.
    if [ ! -d /backups/.lock ]; then
      ! mkdir /backups/.lock 2>/dev/null || break
      [ -d /backups/.lock ] || { echo "the backup volume cannot be written. If it is full, see docs/panel-recovery.md"; space; exit 1; }
    fi
    [ "$(date +%s)" -lt "$lock_end" ] || { echo "another backup or restore still holds the backup volume (/backups/.lock): $(cat /backups/.lock/owner 2>/dev/null)"; exit 1; }
    sleep 5
  done
  echo "$lock_id" >/backups/.lock/owner
}
# Only its own lock: another job may have taken a stale one over.
unlock() { [ "$(cat /backups/.lock/owner 2>/dev/null)" != "$lock_id" ] || rm -rf /backups/.lock; }
# The shell is the first process of its container, which ignores a stop
# signal unless it handles it, and a shell handles one only between two
# commands. So the long commands run through `run`, which a signal ends at
# once: the command is stopped and the EXIT trap of the script gives the lock
# back. Without that, a job that is stopped holds the lock for two hours.
child=
run() {
  "$@" &
  child=$!
  wait "$child"
}
trap '[ -z "$child" ] || kill "$child" 2>/dev/null || true; exit 143' TERM INT
# Says how full the backup volume is when a step runs out of room.
space() { echo "the backup volume:"; df -h /backups | tail -1; ls -l /backups; }
