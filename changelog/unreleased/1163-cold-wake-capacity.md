# Breaking: limited cold starts require a game readiness signal

If you use a positive `operator.wakeStartLimit`, configure a game readiness probe or a declared A2S/RCON player query for each sleeping game, and update pinned agents that report those queries. The game now keeps its slot while its world loads. A game that cannot schedule can give its slot to another wake and retry later. The default limit of zero continues to allow unlimited wakes. [Wake configuration and qualification](../../docs/wake-qualification.md) · [PR #1163](https://github.com/GameplanePanel/Gameplane/pull/1163)
