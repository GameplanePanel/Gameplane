# Breaking: audit fixes for trusted proxies, upload free space, restore checks, schema guard

`--trusted-proxies` and the `api.trustedProxies` chart value were ignored; they
now apply, so an install that sets a custom list starts using it after the
upgrade. A custom list replaces the built-in defaults: before upgrading, check
that it contains every ingress or proxy range the API must trust. Chunked
uploads (every SFTP write) are refused when the game volume
has less than 64 MiB free, and a restore is refused before the volume is
cleared when the archive cannot fit or a link would point outside it. The API
no longer starts on a database migrated by a newer version unless
`GAMEPLANE_ALLOW_NEWER_SCHEMA=true` is set for an emergency rollback, and a
Secret named `<server>-agent-tls` that Gameplane did not create now blocks that
server until it is deleted or renamed. See
[security](../../docs/security.md) and [compatibility](../../docs/compatibility.md).
[PR #1193](https://github.com/GameplanePanel/Gameplane/pull/1193)
