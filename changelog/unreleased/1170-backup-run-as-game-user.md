# Backups no longer fail on files only the game's user may read

Backup and restore jobs now run as the game server's own user and group, so a
file that only its owner may read (Minecraft writes `level.dat` that way) no
longer fails the backup with "permission denied", and restored files belong to
the game's user again. Servers that run as root or with the image's default
user keep the standard job user 65532. Nothing to do when upgrading. [PR #1170](https://github.com/GameplanePanel/Gameplane/pull/1170)
