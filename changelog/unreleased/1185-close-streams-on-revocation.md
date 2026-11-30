# Open streams close when access is revoked on SQLite, and stalled request bodies time out

On installs that use SQLite (the default), a console, log, live event or file
stream that was already open kept working after logout, session expiry, a
password reset or the removal of a role or server grant. Every open stream is
now re-checked every 5 seconds, as PostgreSQL installs already did, and is
closed when its session or permission is gone. The API also closes a
connection whose request body stalls for 60 seconds (large uploads may take as
long as they need while data keeps arriving) and keep-alive connections idle
for 2 minutes. See [Security](../../docs/security.md). [PR #1185](https://github.com/GameplanePanel/Gameplane/pull/1185)
