# Backup archive uploads work through the dashboard proxy

Restoring a server from an uploaded archive in the dashboard no longer stops
at 512 MiB: the dashboard's nginx and a new `gameplane-backups-upload` Ingress
now follow `backups.maxUploadSize` for that route and stream the upload to the
API without buffering it, so a cancelled upload is recorded at once. Other
ingress controllers need an equivalent per-route body-size setting
([install guide](../../docs/install.md)). [PR #1248](https://github.com/GameplanePanel/Gameplane/pull/1248)
