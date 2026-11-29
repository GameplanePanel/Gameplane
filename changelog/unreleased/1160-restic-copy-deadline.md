# Give nonfreezing Restic backups the remaining Job time

Large live backups can continue past the freeze timeout when the game only flushes its saves or explicitly reports that it cannot pause them. A paused game still has the shorter freeze limit, and a worker retry keeps the original deadline. [PR #1160](https://github.com/GameplanePanel/Gameplane/pull/1160)
