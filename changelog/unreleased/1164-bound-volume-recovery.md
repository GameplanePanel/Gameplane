# Restore and wipe bound volumes on tainted game workers

Restic restore and wipe Jobs can now run on the configured game pool when a local volume is already bound there. To recover a volume on a differently tainted former pool, add its exact taint key and value to `operator.gameWorkloadPolicy.recoveryPools`. [Recovery placement](../../docs/production-placement.md#recovering-volumes-on-a-former-game-worker-pool) · [PR #1164](https://github.com/GameplanePanel/Gameplane/pull/1164)
