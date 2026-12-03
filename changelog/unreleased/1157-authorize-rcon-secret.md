# Breaking: Grant access to external RCON Secret keys

Before upgrading servers that use `rcon.passwordSecretRef`, annotate each external Secret with the GameServer UID and the permitted key. The operator checks this grant before creating or updating the workload, including servers running pinned template revisions. [Migration instructions](../../docs/module-authoring.md#authorize-an-external-rcon-secret) [PR #1157](https://github.com/GameplanePanel/Gameplane/pull/1157)
