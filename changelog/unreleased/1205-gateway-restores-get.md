# Upload restore works on remote clusters

Restoring an uploaded backup archive to a server on a remote (gateway) cluster
always failed with "restore lookup unavailable", because the gateway was not
allowed to read Restore objects. The gateway Role now has read access to
Restores. Upgrade the chart on each remote cluster to get the fix. See
[gateway install](../../docs/gateway-install.md).
[PR #1205](https://github.com/GameplanePanel/Gameplane/pull/1205)
