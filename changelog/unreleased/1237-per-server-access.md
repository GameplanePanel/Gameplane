# Breaking: replace beta grants with per-server roles and Blocks

Stage the new API and operator, then [fence the panel and back up the database](../../docs/upgrades/per-server-access.md) before the reset removes collaborator and supplemental grants.
For [Argo CD and offline Helm renders](../../docs/argocd.md#upgrades-and-rollback), set `api.accessMaintenance=true` and `api.accessResetCheckpoint=""` during the reset, then disable maintenance with the [verified policy digest](../../docs/upgrades/per-server-access.md#refresh-the-recovery-checkpoint) in `api.accessResetCheckpoint`.
Before reopening, upgrade agents, gateways, capture sidecars, [DNS managers](../../docs/dns.md) and the SFTP daemon, then [re-enroll remote SFTP endpoints](../../docs/sftp.md#remote-clusters).
When [restoring grants](../../docs/upgrades/per-server-access.md#verify-and-reopen) or [inviting people](../../docs/standalone-panel.md#account-and-server-invitations), remember that full console access includes [installed quick actions and live game replies](../../docs/module-authoring.md#actions). [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
