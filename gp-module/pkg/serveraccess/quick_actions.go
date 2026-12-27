package serveraccess

import (
	"slices"
	"strings"
)

// A colon cannot occur in a module's local IDs. A later declaration can
// therefore never take over a grant for a panel-offered quick action.
const quickPrefix = "quick:"

// QuickActionID names a panel-offered selector independently of local IDs.
func QuickActionID(actionID string) string {
	return quickPrefix + actionID
}

func (g Grant) validQuickActionReference(ref PermissionReference) bool {
	id, ok := strings.CutPrefix(ref.ID, quickPrefix)
	if !ok || g.Action != "actions.run" || !actionName.MatchString(id) {
		return false
	}
	// A reference alone resolves the published selector at assignment.
	return len(g.Selectors) == 0 || len(g.Selectors) == 1 && g.Selectors[0] == (Selector{
		ActionID: id, Template: ref.Template, Definition: ref.Definition,
	})
}

// AllPermissions is the set tracked for departures and rollback. Set-wide
// approval uses Permissions alone, never these additional choices.
func (c Candidate) AllPermissions() []PermissionDefinition {
	if len(c.QuickActions) == 0 {
		return c.Permissions
	}
	return slices.Concat(c.Permissions, c.QuickActions)
}

// WithInstalledQuickActions offers narrow, reviewable commands that the
// installed module did not already name. It never publishes a permission,
// modifies a shared role or grants the caller console access.
func (c Candidate) WithInstalledQuickActions(spec map[string]any, image, root string) Candidate {
	c.QuickActions = nil
	caps, _ := spec["capabilities"].(map[string]any)
	rows, _ := caps["actions"].([]any)
	if c.Identity == "" || image == "" || root == "" || len(rows) == 0 || len(rows) > 32 {
		return c
	}
	excluded := map[string]bool{}
	for _, p := range c.Permissions {
		if p.Action == "actions.run" {
			excluded[p.Selector.ActionID] = true
		}
	}
	counts := map[string]int{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		counts[id]++
	}
	var extra Candidate
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		if excluded[id] || counts[id] != 1 || !actionName.MatchString(id) || !reviewableQuickAction(spec, row) {
			continue
		}
		extra.Permissions = append(extra.Permissions, PermissionDefinition{
			ID: QuickActionID(id), Action: "actions.run", Selector: Selector{ActionID: id},
		})
	}
	if len(extra.Permissions) != 0 {
		if described, err := describePermissions(extra, spec, image, root); err == nil {
			c.QuickActions = described.Permissions
		}
	}
	return c
}

// Enforce the same backing-command rules as an authored declaration.
// A native console shortcut or a missing player integration never suffices.
func reviewableQuickAction(spec, row map[string]any) bool {
	m := ClassifyNamedCommand(spec, row)
	if !m.Supported || m.Effect == "console.send" {
		return false
	}
	params, lines, ok := commandShape(spec, row, m.Transport)
	single := row["command"] != nil
	if !ok {
		return false
	}
	for _, raw := range lines {
		line, _ := raw.(string)
		if ValidateCommandReference(line, single) != nil {
			return false
		}
		for _, match := range moduleParameter.FindAllStringSubmatch(line, -1) {
			if params[match[1]] == nil {
				return false
			}
		}
	}
	switch m.Effect {
	case "players.kick", "players.ban", "players.unban":
		rcon, _ := spec["rcon"].(map[string]any)
		protocol, _ := rcon["protocol"].(string)
		if protocol == "" || protocol == "none" || protocol == "cli" {
			return false
		}
		if m.Effect != "players.kick" {
			caps, _ := spec["capabilities"].(map[string]any)
			players, _ := caps["players"].(map[string]any)
			bans, _ := players["banList"].(map[string]any)
			command, _ := bans["command"].(string)
			return strings.TrimSpace(command) != ""
		}
	}
	return true
}
