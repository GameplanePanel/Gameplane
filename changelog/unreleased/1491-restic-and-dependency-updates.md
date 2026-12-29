# Restic 0.20.0 and dependency updates

Backups and restores now use restic 0.20.0 by default, which brings two security fixes and several restore fixes. Existing repositories keep working and need no change. If you set `operator.resticImage` yourself, update it to match.
The API's PostgreSQL driver is now pgx 5.14.1, which fixes four published vulnerabilities. [PR #1491](https://github.com/GameplanePanel/Gameplane/pull/1491)
