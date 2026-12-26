# Breaking: replace beta grants with per-server roles and Blocks

Stage the new API and operator, then [fence the panel and back up the database](../../docs/upgrades/per-server-access.md) before the reset removes collaborator and supplemental grants.
For [Argo CD and offline Helm renders](../../docs/argocd.md#upgrades-and-rollback), set `api.accessMaintenance=true` and `api.accessResetCheckpoint=""` during the reset, then disable maintenance with the [verified policy digest](../../docs/upgrades/per-server-access.md#refresh-the-recovery-checkpoint) in `api.accessResetCheckpoint`.
Before reopening, upgrade agents, gateways, capture sidecars, [DNS managers](../../docs/dns.md) and the SFTP daemon, then [re-enroll remote SFTP endpoints](../../docs/sftp.md#remote-clusters).
Use [Users → Review assignments](../../docs/upgrades/per-server-access.md#verify-and-reopen) to restore selected grants and [expiring invitations](../../docs/standalone-panel.md#account-and-server-invitations) to add people to individual servers. [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
