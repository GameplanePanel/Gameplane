# Breaking: replace beta grants with per-server roles and Blocks

People can join individual servers through [expiring invitations](../../docs/standalone-panel.md#account-and-server-invitations), and public share links now follow their creator’s access, including Blocks.
Follow the [retained volume procedure](../../docs/operator-operations.md#re-attach-retained-data) to reuse a primary data claim because the operator refuses to take over another server’s resources.
Before upgrading, [back up and fence the installation](../../docs/upgrades/per-server-access.md), upgrade agents and gateways, [check the SFTP service token](../../docs/sftp.md#local-service-token), and review the collaborator and supplemental grants the reset removes.
Apply the [remote gateway network policy](../../docs/gateway-install.md#private-networking) so stopped servers can serve files and archive workers can send and receive backups in the selected namespaces.
[Argo CD and offline renders](../../docs/argocd.md#upgrades-and-rollback) require `api.accessMaintenance=true` with an empty checkpoint during cutover and the activated policy digest afterward in `api.accessResetCheckpoint` (use `fresh` only for an empty database). [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
