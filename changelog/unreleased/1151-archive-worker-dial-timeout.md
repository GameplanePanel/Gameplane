# Backup uploads and downloads no longer hang when the worker is not reachable yet

Uploading a backup archive to restore from, or downloading one, could hang for about two minutes and then fail when the first connection to the freshly started worker was dropped. The API now gives up on a dropped connection after 5 seconds and retries it for up to 15 seconds. Nothing to configure. [PR #1151](https://github.com/GameplanePanel/Gameplane/pull/1151)
