# Backups no longer fail on files only the game's user may read

Backup and restore jobs now run as the game server's own user and group, so a
file that only its owner may read (Minecraft writes `level.dat` that way) no
longer fails the backup with "permission denied", and restored files belong to
the game's user again. Servers that run as root or with the image's default
user keep the standard job user 65532. The download window also closes as soon
as you press Download and a note above the backups table says the browser has
the download, in place of a fixed 30 second wait. Nothing to do when upgrading. [PR #1170](https://github.com/GameplanePanel/Gameplane/pull/1170)
