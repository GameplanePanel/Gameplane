package serveraccess

import "strings"

// Stable IDs of the permanent editable roles.
const (
	Viewer        = "viewer"
	PowerUser     = "power-user"
	Operator      = "operator"
	Administrator = "administrator"
)

// IsBaseRole reports whether a role must be protected from retirement/deletion.
func IsBaseRole(id string) bool {
	return id == Viewer || id == PowerUser || id == Operator || id == Administrator
}

// This frozen release list is intentionally independent of registry. Registering
// a new action does not opt existing or newly seeded Administrators into it.
const administrator039 = `server.view events.view metrics.view activity.view
power.start power.stop power.restart power.wake logs.live logs.history logs.download console.send
players.count players.roster players.identityDetails players.bans players.banDetails players.operators players.kick players.ban players.unban
allowlist.view allowlist.add allowlist.remove actions.run
files.list files.stat files.read files.download files.create files.write files.upload files.mkdir files.rename files.delete files.archiveDownload files.archiveCreate
sftp.connect content.view content.browse content.install content.update content.installUrl content.upload content.remove content.packInstall content.packReplace content.packRemove
settings.general.view settings.general.edit settings.version.view settings.version.edit settings.game.view settings.game.edit
settings.resources.view settings.resources.edit settings.networking.view settings.networking.edit settings.environment.view settings.environment.edit
settings.lifecycle.view settings.lifecycle.edit settings.placement.view settings.placement.edit settings.security.view settings.security.edit
tunnelCredentials.replace tunnelCredentials.remove network.mappings.add network.mappings.edit network.mappings.remove
backups.view backups.create backups.delete backups.download restores.view restores.upload restores.applyExisting restores.createNew
schedules.view schedules.create schedules.edit schedules.pause schedules.resume schedules.retention schedules.retarget schedules.delete
members.view members.invite members.edit members.remove`

const viewer039 = "server.view events.view"
const power039 = viewer039 + " power.start power.stop power.restart power.wake logs.live logs.history console.send"
const operator039 = power039 + " files.list files.stat files.read files.create files.write files.mkdir settings.general.view settings.general.edit"

// BaseRoleSeeds returns independent initial definitions. Persistence must insert
// them only for an unseeded installation, preserving any subsequent edits.
func BaseRoleSeeds() []Role {
	return []Role{
		seed(Viewer, "Viewer", viewer039),
		seed(PowerUser, "Power User", power039),
		seed(Operator, "Operator", operator039),
		seed(Administrator, "Administrator", administrator039),
	}
}

func seed(id, name, actions string) Role {
	r := Role{ID: id, Name: name}
	for _, action := range strings.Fields(actions) {
		r.Grants = append(r.Grants, Grant{Action: action, Selectors: seedSelectors(id, action)})
	}
	return r
}

func seedSelectors(role, id string) []Selector {
	action := registry[id]
	if action.SelectorKind == NoSelector {
		return nil
	}
	if role == Operator {
		if action.SelectorKind == PathSelector {
			return []Selector{shippedTF2(Selector{Path: "tf/cfg/motd_text.txt", Mode: "exact"})}
		}
		return []Selector{{Field: "description"}}
	}
	if action.SelectorKind == PathSelector {
		return []Selector{{Path: ".", Mode: "subtree"}}
	}
	switch id {
	case "settings.game.view", "settings.game.edit", "settings.environment.view", "settings.environment.edit":
		// The module declares this ordinary hostname as an environment-backed
		// string. Raw Secret references or keys are outside this selection.
		return []Selector{shippedTF2(Selector{Field: "SRCDS_HOSTNAME"})}
	case "actions.run":
		return []Selector{shippedTF2(Selector{ActionID: "broadcast"})}
	case "metrics.view":
		return []Selector{shippedPalworldMetric()}
	}
	var result []Selector
	for _, field := range fieldsFor(id) {
		result = append(result, Selector{Field: field})
	}
	return result
}
