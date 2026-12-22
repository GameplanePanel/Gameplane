# Corrected settings reach a server that crashes on startup

When you change a setting on a server that crashes or hangs before it becomes ready, the operator now restarts it with the new setting. Before, the server could keep the old setting until someone deleted its pod. A server that is still on its first start also restarts with the new setting. Ready servers are not affected by this change. [PR #1351](https://github.com/GameplanePanel/Gameplane/pull/1351)
