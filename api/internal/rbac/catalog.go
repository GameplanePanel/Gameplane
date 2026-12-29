package rbac

import "slices"

// Permission is one entry in the fixed, server-defined catalog. Custom
// roles may be granted any subset of these; the "*" wildcard is reserved
// for the built-in admin role and is never grantable through the API.
type Permission struct {
	Key        string   `json:"key"`
	Label      string   `json:"label"`
	Namespaced bool     `json:"namespaced"`
	Broad      bool     `json:"broad"`
	Overlaps   []string `json:"overlaps,omitempty"`
}

// EditorCatalog describes overlapping historical grants for role authoring.
// Overlap can be partial: the original route, scope, target and credential
// checks still apply. This metadata is never consulted for authorization.
var EditorCatalog = func() []PermGroup {
	extra := map[string][]string{
		"users:read":        {"users:lookup", "bindings:read"},
		"users:manage":      {"bindings:assign", "bindings:revoke"},
		"cluster:manage":    {"cluster:registrations:read"},
		"servers:read":      {"servers:inventory"},
		"servers:write":     {"servers:create"},
		"templates:read":    {"templates:use"},
		"destinations:read": {"destinations:use"},
	}
	for _, route := range infrastructureRoutes {
		if route.broad != "" {
			extra[route.broad] = append(extra[route.broad], route.key)
		}
	}
	groups := slices.Clone(Catalog)
	for i, group := range groups {
		options := slices.Clone(group.Permissions)
		for j, option := range options {
			baseline := fleetRegistry[option.Key]
			if !baseline.Baseline {
				continue
			}
			overlaps := slices.Clone(extra[option.Key])
			for _, effect := range baseline.Operations {
				if defined, ok := fleetRegistry[effect.ID]; ok && !defined.Baseline {
					overlaps = append(overlaps, effect.ID)
				}
			}
			slices.Sort(overlaps)
			options[j].Broad = len(overlaps) > 0
			options[j].Overlaps = slices.Compact(slices.DeleteFunc(overlaps, func(key string) bool { return !ValidPermission(key) }))
		}
		groups[i].Permissions = options
	}
	return groups
}()

// PermGroup groups permissions by the resource they act on, for the
// dashboard's permission picker.
type PermGroup struct {
	Resource    string       `json:"resource"`
	Label       string       `json:"label"`
	Permissions []Permission `json:"permissions"`
}

// Catalog lists permissions accepted by the live role editor, including all
// Spec 039 fleet permissions and the independent theme-source duty.
// The RBAC rule table (rbac.go) and the seeded built-in roles
// (migrations/sqlite/003_roles.sql and its postgres/ twin) must only reference keys that appear here;
// the cross-checks in the tests enforce that.
var Catalog = []PermGroup{
	{Resource: "servers", Label: "Game servers", Permissions: []Permission{
		{Key: "servers:inventory", Label: "View server inventory", Namespaced: true},
		{Key: "servers:create", Label: "Create a server from a permitted template", Namespaced: true},
		{Key: "servers:read", Label: "View servers, logs, players, and files", Namespaced: true},
		{Key: "servers:write", Label: "Create, edit, and control servers (only owners and primary panel admins can delete, wipe, or transfer them)", Namespaced: true},
		{Key: "servers:console", Label: "Use the live console (RCON / PTY)", Namespaced: true},
		{Key: "servers:security", Label: "Set or change a server's security overrides (run-as user and group, filesystem group, volume ownership check)", Namespaced: true},
	}},
	{Resource: "backups", Label: "Backups", Permissions: []Permission{
		{Key: "backups:read", Label: "View backups and restores", Namespaced: true},
		{Key: "backups:write", Label: "Create and delete backups", Namespaced: true},
		{Key: "backups:restore", Label: "Restore from a backup", Namespaced: true},
	}},
	{Resource: "schedules", Label: "Backup schedules", Permissions: []Permission{
		{Key: "schedules:read", Label: "View schedules", Namespaced: true},
		{Key: "schedules:write", Label: "Create, edit, and delete schedules", Namespaced: true},
	}},
	{Resource: "templates", Label: "Game templates", Permissions: []Permission{
		{Key: "templates:use", Label: "Use a selected template", Namespaced: true},
		{Key: "templates:create", Label: "Create a template"},
		{Key: "templates:edit", Label: "Edit an existing template"},
		{Key: "templates:admin", Label: "Authorize template creation and changes to workload configuration"},
		{Key: "templates:delete", Label: "Delete a template"},
		{Key: "templates:read", Label: "View templates", Namespaced: false},
		{Key: "templates:write", Label: "Create, edit, and delete templates", Namespaced: false},
	}},
	{Resource: "modules", Label: "Modules", Permissions: []Permission{
		{Key: "modules:catalog:read", Label: "Read the module catalog"},
		{Key: "modules:installed:read", Label: "View installed modules"},
		{Key: "modules:install", Label: "Install a module"},
		{Key: "modules:upgrade", Label: "Upgrade an installed module"},
		{Key: "modules:uninstall", Label: "Uninstall a module"},
		{Key: "modules:author", Label: "Author a module draft"},
		{Key: "modules:read", Label: "View the module catalog and sources", Namespaced: false},
		{Key: "modules:manage", Label: "Install, upgrade, and uninstall modules and sources", Namespaced: false},
	}},
	{Resource: "moduleSources", Label: "Module sources", Permissions: []Permission{
		{Key: "moduleSources:read", Label: "View trusted module sources"},
		{Key: "moduleSources:create", Label: "Create a module source"},
		{Key: "moduleSources:edit", Label: "Edit a module source"},
		{Key: "moduleSources:delete", Label: "Delete a module source"},
		{Key: "moduleSources:upload", Label: "Upload a module bundle"},
		{Key: "moduleSources:removeUpload", Label: "Remove an uploaded module bundle"},
	}},
	{Resource: "themes", Label: "Themes", Permissions: []Permission{
		{Key: "themes:manage", Label: "Manage theme sources", Namespaced: false},
	}},
	{Resource: "destinations", Label: "Backup destinations", Permissions: []Permission{
		{Key: "destinations:use", Label: "Use a selected backup destination", Namespaced: true},
		{Key: "destinations:create", Label: "Create a backup destination", Namespaced: true},
		{Key: "destinations:edit", Label: "Edit a backup destination", Namespaced: true},
		{Key: "destinations:delete", Label: "Delete a backup destination", Namespaced: true},
		{Key: "destinations:replaceCredential", Label: "Replace a backup destination credential", Namespaced: true},
		{Key: "destinations:read", Label: "View backup destinations", Namespaced: true},
		{Key: "destinations:manage", Label: "Create, edit, and delete backup destinations", Namespaced: true},
	}},
	{Resource: "dns", Label: "DNS", Permissions: []Permission{
		{Key: "dns:publish", Label: "Publish server names in a selected DNS zone", Namespaced: true},
	}},
	{Resource: "cluster", Label: "Cluster", Permissions: []Permission{
		{Key: "cluster:registrations:read", Label: "View selected registrations"},
		{Key: "cluster:register", Label: "Register a workload cluster"},
		{Key: "cluster:remove", Label: "Remove a selected registration"},
		{Key: "cluster:configureGateway", Label: "Configure a registered gateway"},
		{Key: "cluster:joinNode", Label: "Issue a local node join command"},
		{Key: "cluster:issueKubeconfig", Label: "Issue a local read kubeconfig"},
		{Key: "cluster:replaceKubeconfig", Label: "Replace a selected registration credential"},
		{Key: "cluster:health:read", Label: "View cluster status and version"},
		{Key: "cluster:nodes:read", Label: "View cluster nodes"},
		{Key: "cluster:storage:read", Label: "View cluster storage"},
		{Key: "cluster:usage:read", Label: "View aggregate capacity and usage"},
		{Key: "security:rootOverrides:read", Label: "View the cluster root override policy"},
		{Key: "security:rootOverrides:enable", Label: "Enable root overrides on the cluster"},
		{Key: "security:rootOverrides:disable", Label: "Disable root overrides on the cluster"},
		{Key: "cluster:read", Label: "View nodes, version, and storage", Namespaced: false},
		{Key: "cluster:manage", Label: "Manage registrations, node joins, kubeconfigs and SFTP service tokens", Namespaced: false},
	}},
	{Resource: "users", Label: "Users", Permissions: []Permission{
		{Key: "users:read", Label: "View users", Namespaced: false},
		{Key: "users:manage", Label: "Create, edit, and delete users and their role bindings", Namespaced: false},
		{Key: "users:list", Label: "List account identities"},
		{Key: "users:edit", Label: "Update an account's contact details"},
		{Key: "users:delete", Label: "Delete a visible account"},
		{Key: "users:profile:read", Label: "View an account's profile and suspension status"},
		{Key: "users:lookup", Label: "Select an account by exact username"},
		{Key: "users:invite", Label: "Invite an account without a local password"},
		{Key: "users:create", Label: "Create an account with an initial password"},
		{Key: "users:assignRole", Label: "Change an account's primary panel role"},
		{Key: "users:disable", Label: "Suspend a visible account"},
		{Key: "users:enable", Label: "Reactivate a visible account"},
		{Key: "users:resetPassword", Label: "Reset a local account password"},
		{Key: "userTokens:read", Label: "View account token metadata"},
		{Key: "userTokens:revoke", Label: "Revoke one account token"},
	}},
	{Resource: "roles", Label: "Roles", Permissions: []Permission{
		{Key: "roles:read", Label: "View roles and the permission catalog", Namespaced: false},
		{Key: "roles:manage", Label: "Create, edit, and delete roles", Namespaced: false},
		{Key: "roles:create", Label: "Create ordinary panel roles"},
		{Key: "roles:edit", Label: "Edit ordinary panel roles"},
		{Key: "roles:delete", Label: "Delete unused ordinary panel roles"},
	}},
	{Resource: "bindings", Label: "Scope assignments", Permissions: []Permission{
		{Key: "bindings:read", Label: "View scope assignments", Namespaced: true},
		{Key: "bindings:assign", Label: "Assign a scoped role", Namespaced: true},
		{Key: "bindings:revoke", Label: "Revoke a scoped role assignment", Namespaced: true},
	}},
	{Resource: "userSftp", Label: "Account SFTP credentials", Permissions: []Permission{
		{Key: "userSftp:read", Label: "View another account's SFTP credential status"},
		{Key: "userSftp:revokeKey", Label: "Revoke an account's SFTP key"},
		{Key: "userSftp:revokePassword", Label: "Revoke an account's SFTP password"},
	}},
	{Resource: "sftp", Label: "Cluster SFTP service", Permissions: []Permission{
		{Key: "sftp:endpoint:read", Label: "View the SFTP endpoint"},
		{Key: "sftp:endpoint:edit", Label: "Configure the SFTP endpoint"},
		{Key: "sftp:tokens:read", Label: "View service-token metadata"},
		{Key: "sftp:tokens:issue", Label: "Issue an SFTP service token"},
		{Key: "sftp:tokens:revoke", Label: "Revoke an SFTP service token"},
	}},
	{Resource: "scopeRoles", Label: "Scoped roles", Permissions: []Permission{
		{Key: "scopeRoles:read", Label: "View scoped role definitions", Namespaced: true},
		{Key: "scopeRoles:create", Label: "Create a scoped role", Namespaced: true},
		{Key: "scopeRoles:edit", Label: "Edit a scoped role", Namespaced: true},
		{Key: "scopeRoles:delete", Label: "Delete an unused scoped role", Namespaced: true},
	}},
	{Resource: "audit", Label: "Audit log", Permissions: []Permission{
		{Key: "audit:scope:read", Label: "View audit events in an authorized workload scope", Namespaced: true},
		{Key: "audit:read", Label: "View the audit log", Namespaced: false},
	}},
	{Resource: "config", Label: "Global settings", Permissions: []Permission{
		{Key: "config:general:read", Label: "View general settings"},
		{Key: "config:general:manage", Label: "Change general settings"},
		{Key: "config:notifications:read", Label: "View notification settings"},
		{Key: "config:notifications:manage", Label: "Change notification settings"},
		{Key: "config:notifications:test", Label: "Send a test notification"},
		{Key: "config:notifications:replaceCredential", Label: "Replace a notification credential"},
		{Key: "config:notifications:removeCredential", Label: "Remove a notification credential"},
		{Key: "config:telemetry:read", Label: "View telemetry settings"},
		{Key: "config:telemetry:manage", Label: "Change telemetry settings"},
		{Key: "config:i18n:read", Label: "View language settings"},
		{Key: "config:i18n:manage", Label: "Change language settings"},
		{Key: "config:modRegistries:read", Label: "View mod registry settings"},
		{Key: "config:modRegistries:manage", Label: "Change mod registry settings"},
		{Key: "config:modRegistries:replaceCredential", Label: "Replace a mod registry credential"},
		{Key: "config:modRegistries:removeCredential", Label: "Remove a mod registry credential"},
		{Key: "config:auth:read", Label: "View redacted sign-in settings"},
		{Key: "config:read", Label: "View global settings", Namespaced: false},
		{Key: "config:manage", Label: "Change global settings", Namespaced: false},
	}},
	{Resource: "captures", Label: "Network captures", Permissions: []Permission{
		{Key: "captures:node:read", Label: "Read node captures"},
		{Key: "captures:node:enable", Label: "Enable node captures"},
		{Key: "captures:node:disable", Label: "Disable node captures"},
		{Key: "captures:node:start", Label: "Start node captures"},
		{Key: "captures:node:stop", Label: "Stop node captures"},
		{Key: "captures:node:download", Label: "Download node captures"},
		{Key: "captures:node:delete", Label: "Delete node captures"},
		{Key: "captures:server:read", Label: "Read server captures", Namespaced: true},
		{Key: "captures:server:enable", Label: "Enable server captures", Namespaced: true},
		{Key: "captures:server:disable", Label: "Disable server captures", Namespaced: true},
		{Key: "captures:server:start", Label: "Start server captures", Namespaced: true},
		{Key: "captures:server:stop", Label: "Stop server captures", Namespaced: true},
		{Key: "captures:server:download", Label: "Download server captures", Namespaced: true},
		{Key: "captures:server:delete", Label: "Delete server captures", Namespaced: true},
		{Key: "captures:manage", Label: "Enable, start, stop, download, and delete packet captures", Namespaced: true},
	}},
}

// permIndex maps every catalog permission key to its definition.
var permIndex = func() map[string]Permission {
	m := make(map[string]Permission)
	for _, g := range Catalog {
		for _, p := range g.Permissions {
			m[p.Key] = p
		}
	}
	return m
}()

// ValidPermission reports whether key is a real catalog permission. The
// "*" wildcard is intentionally NOT valid — it is reserved for the
// built-in admin role and must never be grantable via the API.
func ValidPermission(key string) bool {
	_, ok := permIndex[key]
	return ok
}

// Namespaced reports whether a permission is scoped to a namespace.
// Unknown keys (and "*") are treated as cluster-scoped — the safe
// default, since cluster-scoped permissions require a cluster-wide
// binding.
func Namespaced(key string) bool {
	if p, ok := fleetRegistry[key]; ok {
		return p.Scope == FleetNamespace
	}
	return permIndex[key].Namespaced
}
