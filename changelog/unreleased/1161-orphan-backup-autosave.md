# Resume autosave after a live backup is deleted

If a backup disappears while autosave is paused, the operator now retries save-on when the agent reconnects. The GameServer reports unresolved recovery in its `RecoveryIntervention` condition and preserves the server's current power settings. [Operator operations](../../docs/operator-operations.md#shared-operation-ownership) · [PR #1161](https://github.com/GameplanePanel/Gameplane/pull/1161)
