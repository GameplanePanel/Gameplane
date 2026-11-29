# CSI restores check the target data volume

A CSI restore requires a free target PVC name and records the bound claim and source snapshot before reporting success. If a claim already exists, the Restore identifies it so you can choose another server name. [Operator guide](../../docs/operator-operations.md) · [PR #1159](https://github.com/GameplanePanel/Gameplane/pull/1159)
