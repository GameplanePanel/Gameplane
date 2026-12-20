# Breaking: replace beta grants with per-server roles and Blocks

Use [expiring invitations](../../docs/standalone-panel.md#account-and-server-invitations) to grant access to individual servers, and review public links with their creators because Blocks and revocations now affect those links too.
[Back up and fence the installation](../../docs/upgrades/per-server-access.md) before the reset clears collaborator and supplemental grants, and follow the [retained volume procedure](../../docs/operator-operations.md#re-attach-retained-data) when reusing a primary data claim.
Upgrade agents and gateways, apply the [remote gateway network policy](../../docs/gateway-install.md#private-networking) for stopped servers and archive workers, and [check the SFTP service token](../../docs/sftp.md#local-service-token).
[Argo CD and offline renders](../../docs/argocd.md#upgrades-and-rollback) require `api.accessMaintenance=true` with an empty checkpoint during cutover and the activated policy digest afterward in `api.accessResetCheckpoint` (use `fresh` only for an empty database). [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
