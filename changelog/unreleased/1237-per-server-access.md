# Breaking: per-server access and manual invitations replace beta access

The per-server access release requires a maintenance window. Activation removes beta collaborator and supplemental scope grants, including on offline registrations. Owners and primary panel roles survive. The built-in primary administrator covers current and future clusters. An ordinary server operation requires the corresponding target view. Manual account invitations require an explicit primary role, and the collaborator endpoint returns HTTP 410 to authorized callers. Review each replacement assignment against the live target UID.

Server Access now brings direct membership, inherited access and access settings together. Role editors group permissions by task. The Server Role Library explains reusable roles and template approvals, and cluster role management shows the scopes an account can administer.

Invitation previews leave accounts, setup links and email untouched until confirmation. Delegated account management checks the target’s panel role, server ownership, memberships and workload bindings. Ownership transfers require an active recipient with a usable sign-in method. Template creation and changes to workload configuration require the additional cluster permission `templates:admin`.

Use `api.accessMaintenance=true` for the fenced Helm upgrade. After activation, supply the checkpoint’s policy digest in `api.accessResetCheckpoint` to reopen the API. Argo CD and all offline API renders, including plain `helm template`, require an explicit checkpoint, maintenance mode or `fresh` for an empty database. PostgreSQL activation uses `pg_restore` to compare the backup’s account and grant data with the fenced policy. Re-enroll remote SFTP daemons and save their endpoint details before reopening traffic. Installations that provision backup Secrets through GitOps can allow named read access with `nativeRBAC.backupDestinationNames`.

Restoring a stored backup requires both `backups.view` and `backups.download` on its source server, including for snapshot-backed provisioning and clones. Live-only log viewers receive new game output without stored lines or setup logs. Update game agents with the panel so the same restriction applies after log rotation. Set up an invited account before granting it additional workload access. Setup links stop working if the account gains another membership, a workload binding or server ownership.

The server console combines recent output and command input. Overview includes events for authorized viewers. The Capture tab requires both cluster support and Network Capture enabled on the server.

[Operator upgrade procedure](../../docs/upgrades/per-server-access.md) · [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
