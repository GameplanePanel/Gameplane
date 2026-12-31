# Breaking: games without a user run as their image's user by default

A game whose template and server set no user now runs as its image's own
default user, as was always intended. Before, a default install refused 20 of
the 35 official games, such as Valheim, Rust and Palworld. That user is often
root inside the container, so the game namespace now enforces the `baseline`
Pod Security level, which still blocks access to the host. The other 15 games
stay under the Restricted profile. `podSecurity.enforceRestricted` now accepts
`auto` (the new default) beside `true` and `false`. Set it to `true` before
upgrading if your install must keep refusing such games. If you upgrade with
`--reuse-values`, add `--set podSecurity.enforceRestricted=auto` to get the new
behaviour. Label game namespaces that you manage yourself `baseline` instead of
`restricted`. Before you change a running install from `auto` to `true`, stop
the games that set no user. See [pod security](https://github.com/GameplanePanel/Gameplane/blob/master/docs/security.md#pod-security).
[PR #1516](https://github.com/GameplanePanel/Gameplane/pull/1516)
