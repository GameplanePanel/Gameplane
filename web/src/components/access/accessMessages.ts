import { defineMessages, type MessageDescriptor } from "react-intl";

const descriptors = defineMessages({
  rebind: {
    id: "web.access.rebind",
    defaultMessage: "Rebind",
    description: "Review and bind a stale assignment to a new workload identity",
  },
  changeRole: {
    id: "web.access.change_role",
    defaultMessage: "Change role",
    description: "Replace an existing scoped assignment with a different role in one reviewed operation",
  },
  inactive: {
    id: "web.access.assignment_inactive",
    defaultMessage: "Inactive",
    description: "Binding belongs to an unavailable or previous registration or namespace identity",
  },
  pendingInvitation: {
    id: "web.access.account_setup.pending_hint",
    defaultMessage: "No setup link will be sent. An administrator can issue one when password setup is available.",
    description: "Explain a passwordless invitation without email when the inviter cannot issue a private setup link.",
  },
  labelDetail: {id:"web.access.label_detail",defaultMessage:"{label} · {detail}",description:"A label with its associated access detail or identity"},
  scopeLocation: {id:"web.access.scope_location",defaultMessage:"{cluster} / {namespace}",description:"Access scope location with the cluster name and its namespace or cluster-wide label"},
  accountNumber: {id:"web.access.account_number",defaultMessage:"#{id}",description:"Compact account identifier"},
  actionsCount: {id:"web.access.actions_count",defaultMessage:"{count, plural, one {# action} other {# actions}}",description:"Number of server actions in a role"},
  blockIds: {id:"web.access.block_ids",defaultMessage:"Blocks · {ids}",description:"Block rule IDs affecting this access decision"},
  library: {
    id: "web.access.library",
    defaultMessage: "Server Role Library",
    description: "Primary administrator's library of reusable server roles",
  },
  newRole: {
    id: "web.access.new_role",
    defaultMessage: "Create role",
    description: "Start creating a reusable role",
  },
  roleId: {
    id: "web.access.role_id",
    defaultMessage: "Role ID",
    description: "Permanent identifier for a role",
  },
  roleName: {
    id: "web.access.role_name",
    defaultMessage: "Role name",
    description: "Display name for a role",
  },
  action: {
    id: "web.access.action",
    defaultMessage: "Action",
    description: "One explicitly selected server action",
  },
  actions: {
    id: "web.access.actions",
    defaultMessage: "Server actions",
    description: "Selectable action grants on a server",
  },
  templatePermissions: {
    id: "web.access.template_permissions",
    defaultMessage: "GameTemplate permissions",
    description: "Reviewed template permissions selectable in a reusable server role",
  },
  quickPermissions: {
    id: "web.access.quick_permissions",
    defaultMessage: "Quick actions",
    description: "Individually selectable game commands grouped by their reviewed installation",
  },
  permissionWithdrawn: {
    id: "web.access.permission_withdrawn",
    defaultMessage: "This definition is no longer published.",
    description: "A saved role selection whose reviewed definition is unavailable",
  },
  selectionUnavailable: {
    id: "web.access.selection_unavailable",
    defaultMessage: "This selection is unavailable for new assignments.",
    description: "A previously selected role or permission is missing from the current choices. The reviewer can deselect it.",
  },
  prerequisites: {
    id: "web.access.prerequisites",
    defaultMessage: "Required views",
    description: "Views that an action requires",
  },
  rawConsoleEffect: {
    id: "web.access.raw_console_effect",
    defaultMessage: "Raw console commands can change game settings and moderate players when the game accepts those commands. Full console access also includes installed quick actions and live replies that can contain player identifiers.",
    description: "Access review notice when a role grants raw console input",
  },
  rawFileEffect: {
    id: "web.access.raw_file_effect",
    defaultMessage: "Writing raw files can change game settings or startup behavior when the selected paths include those files.",
    description: "Effect of raw file edits within the granted selectors",
  },
  backupExportEffect: {
    id: "web.access.backup_export_effect",
    defaultMessage: "A backup download exports the whole archive, including any saved passwords and configuration files.",
    description: "Scope of a whole-server backup download",
  },
  restoreOverwriteEffect: {
    id: "web.access.restore_overwrite_effect",
    defaultMessage: "Confirming a restore can overwrite data on the selected server.",
    description: "Effect of confirming recovery into an existing server",
  },
  addSelector: {
    id: "web.access.add_selector",
    defaultMessage: "Add selector",
    description: "Add another field, path or game action to this grant",
  },
  field: {
    id: "web.access.field",
    defaultMessage: "Field",
    description: "An explicit field selector",
  },
  path: {
    id: "web.access.path",
    defaultMessage: "Path",
    description: "Path relative to server data",
  },
  command: {
    id: "web.access.command",
    defaultMessage: "Game action ID",
    description: "Exact identifier of a trusted game action",
  },
  template: {
    id: "web.access.template",
    defaultMessage: "Template identity",
    description: "Trusted template identifier qualifying a selector",
  },
  definition: {
    id: "web.access.definition",
    defaultMessage: "Definition",
    description: "Effective template definition qualifying a selector",
  },
  pathMode: {
    id: "web.access.path_mode",
    defaultMessage: "Path scope",
    description: "Choose exact path or subtree",
  },
  exact: {
    id: "web.access.exact",
    defaultMessage: "Exact path",
    description: "Limit access to the selected path",
  },
  subtree: {
    id: "web.access.subtree",
    defaultMessage: "Subtree",
    description: "Access includes descendants of the selected path",
  },
  remove: {
    id: "web.access.remove",
    defaultMessage: "Remove",
    description: "Remove the selected access entry",
  },
  resetToDefault: {
    id: "web.access.reset_to_default",
    defaultMessage: "Reset to default",
    description: "Role editor: button that fills the form with what a built-in role shipped with, without saving; keep it short",
  },
  preview: {
    id: "web.access.preview",
    defaultMessage: "Preview impact",
    description:
      "Request the server's current before and after access projection",
  },
  before: {
    id: "web.access.before",
    defaultMessage: "Before",
    description: "Current grants in an access impact preview",
  },
  after: {
    id: "web.access.after",
    defaultMessage: "After",
    description: "Proposed grants in an access impact preview",
  },
  confirm: {
    id: "web.access.confirm",
    defaultMessage: "Confirm change",
    description: "Apply the exact previewed access change",
  },
  cancel: {
    id: "web.access.cancel",
    defaultMessage: "Cancel",
    description: "Close an access editor",
  },
  edit: {
    id: "web.access.edit",
    defaultMessage: "Edit",
    description: "Edit the selected role or assignment",
  },
  retire: {
    id: "web.access.retire",
    defaultMessage: "Retire",
    description: "Prevent new assignments of a custom role",
  },
  retired: {
    id: "web.access.retired",
    defaultMessage: "Retired",
    description: "Role is unavailable for new assignments",
  },
  delete: {
    id: "web.access.delete",
    defaultMessage: "Delete",
    description: "Delete an unused role",
  },
  references: {
    id: "web.access.references",
    defaultMessage: "Affected assignments",
    description: "Current direct or scoped references to this live role",
  },
  none: {
    id: "web.access.none",
    defaultMessage: "None",
    description: "Empty access assignment or grant list",
  },
  loading: {
    id: "web.access.loading",
    defaultMessage: "Loading access…",
    description: "Loading authenticated access information",
  },
  future: {
    id: "web.access.future",
    defaultMessage:
      "A scope assignment also covers matching future servers. Current fleet coverage may be incomplete.",
    description: "Explain scope references with incomplete live inventory",
  },
  roleLibraryNote: {
    id: "web.access.library_note",
    defaultMessage:
      "Define reusable permissions for a server. Assign a role from Server Access, or use it on a cluster or namespace. Editing a role affects everyone who already has it.",
    description: "Server role library introduction",
  },
  filter: {
    id: "web.access.filter",
    defaultMessage: "Find an action",
    description: "Search action identifiers in the permission picker",
  },
  list: {
    id: "web.access.list",
    defaultMessage: "Direct memberships",
    description: "Individual assignments bound to the current server",
  },
  inherited: {
    id: "web.access.inherited",
    defaultMessage: "Inherited access",
    description: "Permissions supplied by panel and workload scope roles",
  },
  personAccess: {
    id: "web.access.person",
    defaultMessage: "Access",
    description: "View a person's three layers of access",
  },
  rolePermissions: {
    id: "web.access.role_permissions",
    defaultMessage: "Roles & Permissions",
    description: "Cluster access administration tab",
  },
  scopes: {
    id: "web.access.scopes",
    defaultMessage: "Cluster / namespace access",
    description: "Workload scope assignments for a person",
  },
  serverAccess: {
    id: "web.access.servers",
    defaultMessage: "Server access",
    description: "Exact per-server assignments for a person",
  },
  panel: {
    id: "web.access.panel_access",
    defaultMessage: "Panel access",
    description: "Access supplied by a person's primary panel role",
  },
  invite: {
    id: "web.access.invite",
    defaultMessage: "Invite member",
    description: "Start an explicit direct server assignment",
  },
  username: {
    id: "web.access.username",
    defaultMessage: "Exact username",
    description: "Enter the exact identifier of an account",
  },
  named: {
    id: "web.access.named",
    defaultMessage: "Named roles",
    description: "Choose reusable server roles for a member",
  },
  custom: {
    id: "web.access.custom",
    defaultMessage: "Custom permissions",
    description: "Assign individual server actions",
  },
  denied: {
    id: "web.access.denied",
    defaultMessage: "Access details are unavailable.",
    description: "Projected access view is unavailable to this caller",
  },
  namespace: {
    id: "web.access.namespace",
    defaultMessage: "Namespace",
    description: "Managed namespace for a workload scope",
  },
  clusterWide: {
    id: "web.access.cluster_wide",
    defaultMessage: "Whole cluster",
    description: "Scope covering all managed namespaces on one cluster",
  },
  scopeRoles: {
    id: "web.access.scope_roles",
    defaultMessage: "Role definitions",
    description: "Definitions available for a workload scope",
  },
  duties: {
    id: "web.access.duties",
    defaultMessage: "Infrastructure permissions",
    description: "Fleet duties within a workload scope",
  },
  inheritedRoles: {
    id: "web.access.inherited_roles",
    defaultMessage: "Inherited server roles",
    description: "Named roles inherited on matching servers",
  },
  add: {
    id: "web.access.add",
    defaultMessage: "Add",
    description: "Add a selected permission or assignment",
  },
  assignments: {
    id: "web.access.assignments",
    defaultMessage: "Assignments",
    description: "Links between accounts and scoped role definitions",
  },
});

export const accessMessages: Record<keyof typeof descriptors, MessageDescriptor> = descriptors;
