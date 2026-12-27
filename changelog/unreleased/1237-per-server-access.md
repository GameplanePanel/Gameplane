# Breaking: replace beta grants with per-server roles and Blocks

Stage the new API and operator, then [fence the panel and back up the database](../../docs/upgrades/per-server-access.md) before the reset removes collaborator and supplemental grants.
For [Argo CD and offline Helm renders](../../docs/argocd.md#upgrades-and-rollback), set `api.accessMaintenance=true` and `api.accessResetCheckpoint=""` during the reset, then disable maintenance with the [verified policy digest](../../docs/upgrades/per-server-access.md#refresh-the-recovery-checkpoint) in `api.accessResetCheckpoint`.
Before reopening, upgrade agents, gateways, capture sidecars, [DNS managers](../../docs/dns.md) and the SFTP daemon, then [re-enroll remote SFTP endpoints](../../docs/sftp.md#remote-clusters).
When [restoring access](../../docs/upgrades/per-server-access.md#verify-and-reopen) or [inviting people](../../docs/standalone-panel.md#account-and-server-invitations), review [individual quick actions and full console shortcuts](../../docs/module-authoring.md#actions) separately and recheck earlier CS2 pause and resume grants against the named permissions in CS2 1.3.0. [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)

The three server settings that v0.6.5 limited to admins change once more: every permission (`*`) on the server's namespace is no longer enough for DNS public mappings, service annotations and `exec` probes. For [DNS public mappings](../../docs/dns.md#public-mappings) an admin can grant the networking edit permission for that one field on a server.
