# Canary rollouts no longer halt on routine status updates

The `hack/rollout/canary.py` runner guarded its GameServer patches on the resource version, so a status update from the operator between reading and patching a server halted the rollout with "the server rejected our request". Patches now check the server's identity and spec generation instead, which still stops on a real concurrent change.

[PR #1204](https://github.com/GameplanePanel/Gameplane/pull/1204)
