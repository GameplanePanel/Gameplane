# Breaking: Game-managed RCON password files require Linux 5.6 or newer

The agent resolves game-managed RCON password files on the game data volume at each connection. These files require Linux 5.6 or newer and must be regular files of at most 1 MiB. Separately mounted Kubernetes Secrets continue to rotate on reconnect. [PR #1156](https://github.com/GameplanePanel/Gameplane/pull/1156)
