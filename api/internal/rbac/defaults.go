package rbac

import "slices"

// RoleDefaults is the definition an editable built-in panel role ships with.
type RoleDefaults struct {
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

// builtinDefaults repeats the operator and viewer rows seeded by
// migrations/{sqlite,postgres}/003_roles.sql. Those frozen migrations only run
// once, so the role editor needs the values here to offer a reset.
// TestDefaultsFor_MatchesSeededRoles keeps both in step. Permissions are sorted.
var builtinDefaults = map[string]RoleDefaults{
	RoleOperator: {
		Description: "Manage game servers, backups, templates, and schedules.",
		Permissions: []string{
			"backups:read", "backups:restore", "backups:write",
			"cluster:read",
			"destinations:read",
			"modules:read",
			"roles:read",
			"schedules:read", "schedules:write",
			"servers:console", "servers:read", "servers:write",
			"templates:read", "templates:write",
		},
	},
	RoleViewer: {
		Description: "Read-only access across the control panel.",
		Permissions: []string{
			"backups:read",
			"cluster:read",
			"destinations:read",
			"modules:read",
			"roles:read",
			"schedules:read",
			"servers:read",
			"templates:read",
		},
	},
}

// DefaultsFor returns a copy of the shipped definition of an editable built-in
// role, or nil for the admin role and every custom role.
func DefaultsFor(name string) *RoleDefaults {
	d, ok := builtinDefaults[name]
	if !ok {
		return nil
	}
	d.Permissions = slices.Clone(d.Permissions)
	return &d
}
