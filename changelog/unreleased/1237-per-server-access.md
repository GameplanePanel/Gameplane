# Breaking: replace beta grants with per-server access

The upgrade removes collaborator and supplemental scope grants, including on offline clusters, and preserves ownership and primary panel roles.
Follow the [fenced upgrade procedure](../../docs/upgrades/per-server-access.md) to back up the installation, activate the reset and save a version 2 checkpoint.
Upgrade agents, gateways and capture sidecars, re-enroll remote SFTP endpoints and review each former assignment before reopening access.
[Invitations](../../docs/standalone-panel.md#account-and-server-invitations) now require an explicit panel role and support expiring setup links. [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
