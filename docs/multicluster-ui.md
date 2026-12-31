# Cluster administration

One central login manages independent registered clusters. A cluster contains
nodes and game servers; registering another cluster is separate from adding a
node. Dashboard, Servers, Backups and Search combine authorized resources across
clusters. See [Unified dashboard and server management](unified-dashboard.md)
for filtering and server navigation.

## Registered clusters

The **Clusters** page (`/clusters`) lists authorized registrations with their
display name, stable ID, Kubernetes API health, version and last check when
available. **Local** identifies the central cluster in combined installations;
standalone panels have no Local entry and can start with no registrations. The
directory is available to cluster managers and users who can discover a
registration through their workload, inventory or configuration permissions.

- **View Details** opens the cluster overview, with tabs for Nodes, Configuration and Roles & Permissions.
- **View Nodes** opens `/nodes?cluster=<id>` when the user has its inventory
  permission. It does not change the remembered infrastructure selection.
- **View Servers** opens the server list filtered to that cluster.
- **SFTP** manages the cluster's [SFTP](sftp.md) endpoint and tokens, for users
  with `cluster:manage`.
- Connection health reports Kubernetes API connectivity. It does not establish
  gateway readiness or game health.

Users with `cluster:manage` can register a target through **Register cluster**.
Registration grants no workload access by itself. See
[standalone setup](standalone-panel.md) or [combined installation](install.md) and
[remote agent access](multicluster-agent-gateway.md) for gateway credentials.

## Node inventory

The **Nodes** page (`/nodes`) combines all authorized clusters by default. Its
cluster filter issues a narrower backend request; search, status and sortable
columns help find nodes within the returned inventory. Rows keep the pair of
cluster ID and node name as their identity. Desktop uses a table; mobile uses
stacked rows with the same fields. Ready counts, reporting clusters and weighted
CPU/memory summaries show their coverage. Missing metrics remain unknown.

Unavailable or truncated clusters remain filterable and show incomplete coverage.
Changing the filter cannot substitute another cluster's data. The Nodes tab at
`/clusters/<id>?tab=nodes` reuses the inventory with a fixed cluster. Old `/cluster`
bookmarks redirect to Nodes with their remembered selection.

**Add node** requires an explicit target when viewing all clusters. Node-join
tokens remain local-only and require permission and installation support.
Changing targets discards pending join results and commands.

## Cluster configuration

`/clusters/<id>?tab=configuration` owns kubeconfig access, read-only installation
storage, backup destinations, security (root override) settings and remote
registration removal. Kubeconfig issuance
and installation storage remain local-only. Remote access and storage are managed
in that cluster's installation. Backup destination requests, drafts and permissions
use the selected cluster and namespace. Opening cluster configuration directly
defaults to `gameplane-games`. Removal requires confirmation and never applies to Local.

From a server’s **Settings → Scheduled backups**, **Manage destinations** opens
that server’s cluster configuration with its namespace selected. The **Back up now**
dialog offers the same link when the server has no destinations. Both links require
permission to read and manage destinations in that cluster and namespace.

Panel settings retain central authentication, telemetry, registries and
notifications. Old `/admin?section=backups` links lead users to the owning cluster
configuration without issuing an ambient destination request. Discovering a
registration for configuration does not grant node inventory access.

## User access

The registered kubeconfig needs [named Namespace reads](gateway-install.md#remote-workload-identity) for the UID of every managed namespace, including when a primary panel administrator opens the cluster. Check these separately from [remote inventory permissions](gateway-install.md#remote-inventory-permissions) and the user's cluster and namespace grants.

Open the cluster's **Roles & Permissions** tab to review or create a workload role for a registration or namespace. Select the infrastructure permissions the person needs. Leave server-role inheritance empty for infrastructure-only access, or select the server roles that should apply to current and future matching servers. A published template-only role applies only to servers that match its approved identity.

Preview the assignment before confirming it. The preview counts distinct matching servers, breaks them down by inherited role and verified game template, and shows which servers gain or lose visibility for an assignee. A server that matches two roles contributes once to the distinct total. Review each server's visibility sources and Blocks. Game-neutral roles cover future servers throughout the scope. Published game roles apply when the effective template matches.

A verified empty scope shows zero. When the reviewer can see only part of the inventory, the panel reports verified lower bounds and marks unverified counts as unknown. An unreachable namespace identity prevents confirmation. A review lasts up to 15 minutes. Newly created servers follow the reviewed inheritance rule. A changed policy, a replacement identity or changed effects on a reviewed server require a fresh preview.

The same assignment appears in the person's access view alongside their primary panel role and direct server memberships. Granting or removing it updates the person's current session on its next request. Removing a scope grant preserves independent grants on the same server.

The built-in primary panel administrator can reach new registrations immediately. A remote credential change or same-named namespace replacement requires comparing the actual identity with the stored grant. Use the explicit rebind preview to attach a role to a replacement. [Server permissions](security.md#per-server-access)

Accounts, roles, audit and installation settings remain centrally managed. Their
requests do not inherit the inventory selection. Combined panels manage the local
module catalog; standalone panels require an explicit remote target for modules
and sources.

**MCP access.** Personal MCP tokens read through the API with the same per-cluster
grants as the dashboard. A session lists every cluster the user may read, and an
ungranted cluster answers like an unknown one. See
[`docs/security.md`](security.md#mcp-server-optional).
