# Fixes for backups, mods, wipes and themes

- Backup files downloaded from Gameplane can be restored when the server's data
  holds absolute symbolic links. Any other archive with such a link is still
  refused.
- Parallel backup downloads respect `backups.maxConcurrentExports`, and the
  download link works in browsers that got the dashboard page instead.
- The mod update check works for CurseForge mods.
- Wiping a server's data runs as the game's user, so it also works on storage
  without fsGroup support (local-path, NFS).
- On a remote cluster that enforces network policies, the gateway can reach the
  files of a stopped server and the backup download and upload workers.
- An impossible player count from a game no longer freezes the server's status.
- Theme and custom CSS with control characters is refused, because it could hide
  an external URL.

[PR #1406](https://github.com/GameplanePanel/Gameplane/pull/1406)
