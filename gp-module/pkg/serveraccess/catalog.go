// Package serveraccess defines the ordinary permissions shared by the module
// validator, server-role editor and API access evaluator.
package serveraccess

import (
	"slices"
	"strings"
)

// Action records unconditional dependencies on the same server UID. Dynamic
// targets (for example a rename victim or backup source) must be resolved from
// the live request. A grant never supplies one of its own prerequisites.
type Action struct {
	ID           string      `json:"id"`
	Operations   []Operation `json:"operations"`
	SelectorKind string      `json:"selectorKind,omitempty"`
	Fields       []string    `json:"fields,omitempty"`
	Required     []string    `json:"required,omitempty"`
	// ViewField fixes the selector on a networking view for non-field actions.
	ViewField string `json:"viewField,omitempty"`
	// Check identifies the additional operation-specific gate the transport
	// must resolve before dispatch, including other paths, UIDs and effects.
	Check string `json:"check,omitempty"`
}

// The four shapes accepted by explicit grants. Fields on module-backed
// settings, status metrics and commands require a trusted template definition.
const (
	NoSelector     = ""
	FieldSelector  = "field"
	PathSelector   = "path"
	ActionSelector = "action"
)

// Each row enumerates literal IDs. A new verb in a family does not inherit the
// family's dependencies, capabilities or approved set of assignees by prefix.
var registry = buildCatalog()

func buildCatalog() map[string]Action {
	actions := map[string]Action{}
	add := func(ids, kind, required, check, field string) {
		for _, id := range strings.Fields(ids) {
			deps := strings.Fields(required)
			if id != "server.view" {
				deps = append([]string{"server.view"}, deps...)
			}
			if _, exists := actions[id]; exists {
				panic("duplicate server action: " + id)
			}
			actions[id] = Action{ID: id, SelectorKind: kind, Required: deps, Check: check, ViewField: field}
		}
	}
	add("server.view", NoSelector, "", "", "")
	add("events.view activity.view", NoSelector, "", "redacted-uid-projection", "")
	add("metrics.view", FieldSelector, "", "effective-module-metric", "")
	add("power.start power.stop power.restart", NoSelector, "", "", "")
	add("power.wake", NoSelector, "", "wake-enabled", "")
	add("logs.live logs.history logs.download", NoSelector, "", "", "")
	add("console.send", NoSelector, "logs.live", "console-transport", "")
	add("players.count players.roster players.bans players.operators", NoSelector, "", "module-player-projection", "")
	add("players.identityDetails", NoSelector, "", "visible-player-projection", "")
	add("players.banDetails", NoSelector, "players.bans", "", "")
	add("players.kick", NoSelector, "players.roster", "supported-kick", "")
	add("players.ban", NoSelector, "players.bans", "supported-ban-and-roster-if-live", "")
	add("players.unban", NoSelector, "players.bans", "supported-unban", "")
	add("allowlist.view", NoSelector, "", "module-allowlist", "")
	add("allowlist.add allowlist.remove", NoSelector, "allowlist.view", "module-allowlist", "")
	add("actions.run", ActionSelector, "", "reviewed-command-and-effects", "")
	add("files.list files.stat files.read", PathSelector, "", "confined-path", "")
	add("files.download", PathSelector, "files.read", "confined-path", "")
	add("files.create files.mkdir", PathSelector, "files.list", "create-at-parent", "")
	add("files.write", PathSelector, "files.read", "replace-existing-file", "")
	add("files.upload", PathSelector, "", "each-upload-destination", "")
	add("files.rename", PathSelector, "", "both-paths-victim-and-descendants", "")
	add("files.delete", PathSelector, "", "read-files-list-directories", "")
	add("files.archiveDownload", PathSelector, "", "read-download-and-list-sources", "")
	add("files.archiveCreate", PathSelector, "", "read-list-sources-and-create-destination", "")
	add("sftp.connect", NoSelector, "", "endpoint-and-file-grants", "")
	add("content.view content.browse", NoSelector, "", "module-content-policy", "")
	add("content.install content.update", NoSelector, "content.view content.browse", "approved-provider-project-version", "")
	add("content.installUrl content.upload content.remove", NoSelector, "content.view", "module-content-policy", "")
	add("content.packInstall content.packReplace", NoSelector, "content.view content.browse", "pack-diff-and-resulting-effects", "")
	add("content.packRemove", NoSelector, "content.view", "pack-diff-and-resulting-effects", "")
	for _, section := range settingsSections {
		view := "settings." + section + ".view"
		add(view, FieldSelector, "", "redacted-field", "")
		add("settings."+section+".edit", FieldSelector, view, "all-changed-fields-and-effects", "")
	}
	add("tunnelCredentials.replace tunnelCredentials.remove", NoSelector, "settings.networking.view", "credential-recipient", "tunnel.credentials")
	add("network.mappings.add network.mappings.edit network.mappings.remove", NoSelector, "settings.networking.view", "each-mapping-change", "tunnel.frp.remotePorts")
	add("backups.view restores.view schedules.view", NoSelector, "", "verified-resource-uid", "")
	add("backups.create", NoSelector, "backups.view", "strategy-destination-and-power-effects", "")
	add("backups.delete", NoSelector, "backups.view", "verified-resource-uid", "")
	add("backups.download", NoSelector, "backups.view", "archive-capable-source", "")
	add("restores.upload", NoSelector, "restores.view", "bind-staging-to-destination", "")
	add("restores.applyExisting", NoSelector, "restores.view", "restore-uid-generation-source-and-destination", "")
	// New-server recovery always evaluates on the source. Overwriting an
	// existing target can involve a different source, checked by the adapter.
	add("restores.createNew", NoSelector, "backups.view backups.download restores.view", "unused-name-and-provisioning", "")
	add("schedules.create schedules.edit schedules.resume schedules.retention", NoSelector, "schedules.view", "resulting-job-effects", "")
	add("schedules.pause schedules.delete", NoSelector, "schedules.view", "verified-resource-uid", "")
	add("schedules.retarget", NoSelector, "schedules.view", "both-server-uids-destination-and-job-effects", "")
	add("members.view", NoSelector, "", "", "")
	add("members.invite members.edit members.remove", NoSelector, "members.view", "delegation-ceiling-and-pending-review", "")
	mapOperations(actions)
	return actions
}

var settingsSections = []string{"general", "version", "game", "resources", "networking", "environment", "lifecycle", "placement", "security"}

// Lookup returns an independent copy so that callers cannot mutate policy.
func Lookup(id string) (Action, bool) {
	a, ok := registry[id]
	a.Required = slices.Clone(a.Required)
	a.Operations = slices.Clone(a.Operations)
	return a, ok
}

// Catalog returns the complete catalog ordered by stable action ID.
func Catalog() []Action {
	all := make([]Action, 0, len(registry))
	for id := range registry {
		a, _ := Lookup(id)
		a.Fields = StaticFields(id)
		all = append(all, a)
	}
	slices.SortFunc(all, func(a, b Action) int { return strings.Compare(a.ID, b.ID) })
	return all
}
