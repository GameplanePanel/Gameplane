# Security: `--help` no longer prints the database password

`api serve --help` and `api bootstrap-admin --help` printed the database connection string from `GAMEPLANE_DB_DSN`, password included, and `serve --help` also printed the OIDC client secret, the CurseForge key and the audit webhook URL. They no longer do. On PostgreSQL the API now also waits up to 30 seconds for the database to accept connections at start, so a panel that starts before its database no longer crashes and restarts. Nothing to do when upgrading. [PR #1392](https://github.com/GameplanePanel/Gameplane/pull/1392)
