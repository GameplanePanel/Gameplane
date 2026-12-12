# Breaking: per-server access and manual invitations replace beta access

The per-server access release requires a maintenance window. Activation removes beta collaborator and supplemental scope grants, including on offline registrations. Owners and primary panel roles survive. The built-in primary administrator covers current and future clusters. An ordinary server operation requires the corresponding target view. Manual account invitations require an explicit primary role, and the collaborator endpoint returns HTTP 410 to authorized callers. Review each replacement assignment against the live target UID.

Server Access now brings direct membership, inherited access and access settings together. Role editors group permissions by task. The Server Role Library explains reusable roles and template approvals, and cluster role management shows the scopes an account can administer.

Invitation previews leave accounts, setup links and email untouched until confirmation. Delegated account management checks the target’s panel role, server ownership, memberships and workload bindings. Ownership transfers require an active recipient with a usable sign-in method. Template creation and changes to workload configuration require the additional cluster permission `templates:admin`.

Use `api.accessMaintenance=true` for the fenced Helm upgrade. PostgreSQL activation needs `pg_restore` in the maintenance job. Re-enroll remote SFTP daemons and save their endpoint details before reopening traffic. Installations that provision backup Secrets through GitOps can allow named read access with `nativeRBAC.backupDestinationNames`.

The server console combines recent output and command input. Overview includes events for authorized viewers. The Capture tab requires both cluster support and Network Capture enabled on the server.

[Operator upgrade procedure](../../docs/upgrades/per-server-access.md) · [PR #1237](https://github.com/GameplanePanel/Gameplane/pull/1237)
