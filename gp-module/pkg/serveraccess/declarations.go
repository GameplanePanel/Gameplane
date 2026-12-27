package serveraccess

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// PermissionDefinition records what a primary administrator actually reviews.
// Meaning covers the live target, prerequisites, implementation and effects.
type PermissionDefinition struct {
	ID         string         `json:"id"`
	Action     string         `json:"action"`
	Selector   Selector       `json:"selector,omitzero"`
	Definition string         `json:"definition"`
	Meaning    map[string]any `json:"meaning"`
}

// BaseContribution names only the explicitly selected base.
type BaseContribution struct {
	BaseRole    string   `json:"baseRole"`
	Permissions []string `json:"permissions"`
}

// DeclaredRole is an optional assignable bundle local to a template.
type DeclaredRole struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName"`
	Permissions []string `json:"permissions"`
}

// Candidate contains the effective declarations of one installed template.
// Building it is read-only. Publication and activation are separate decisions.
type Candidate struct {
	Identity                string                 `json:"identity"`
	Permissions             []PermissionDefinition `json:"permissions"`
	QuickActions            []PermissionDefinition `json:"quickActions,omitempty"`
	BaseRoleAdditions       []BaseContribution     `json:"baseRoleAdditions"`
	BaseRoleRecommendations []BaseContribution     `json:"baseRoleRecommendations"`
	Roles                   []DeclaredRole         `json:"roles"`
}

// TemplateRoleID qualifies a declaration by verified origin and kind.
func TemplateRoleID(identity, localID string) string {
	sum := sha256.Sum256([]byte(identity + "\x00role\x00" + localID))
	return "template-" + hex.EncodeToString(sum[:])
}

// IsVintageStoryPlayerCount matches the single RCON query whose reply can be
// projected to anonymous counts. Review and dispatch must agree on its scope.
func IsVintageStoryPlayerCount(spec, action map[string]any) bool {
	rcon, _ := spec["rcon"].(map[string]any)
	if spec["game"] != "vintage-story" || rcon["protocol"] != "source" ||
		action["id"] != "server-stats" || action["command"] != "stats" || action["commands"] != nil {
		return false
	}
	switch action["transport"] {
	case nil, "", "rcon":
		params, ok := action["params"].([]any)
		return action["params"] == nil || ok && len(params) == 0
	}
	return false
}

// Loader map keys are IDs. Only the display label on a loader is cosmetic.
// Preserve the source object, including its nested loader definitions.
func contentImplementation(caps map[string]any) any {
	mods, ok := caps["mods"].(map[string]any)
	if !ok {
		return nil
	}
	loaders, ok := mods["loaders"].(map[string]any)
	if !ok {
		return mods
	}
	copyMods := maps.Clone(mods)
	entries := maps.Clone(loaders)
	for id, raw := range loaders {
		if m, ok := raw.(map[string]any); ok {
			item := maps.Clone(m)
			delete(item, "displayName")
			entries[id] = item
		}
	}
	copyMods["loaders"] = entries
	return copyMods
}

// TemplateCandidate binds a structurally validated declaration to the runtime
// inputs of this target. A version, installation name or display label alone
// cannot qualify a permission.
func TemplateCandidate(identity string, spec map[string]any, image, dataRoot string) (Candidate, error) {
	c := Candidate{Identity: identity}
	if spec["serverAccess"] == nil || identity == "" {
		return c, nil
	}
	raw, err := json.Marshal(spec["serverAccess"])
	if err != nil {
		return c, fmt.Errorf("encode declarations: %w", err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("decode declarations: %w", err)
	}
	c.Identity = identity
	// The installed-action proposals come exclusively from the verified
	// installation. A serverAccess declaration cannot supply them.
	c.QuickActions = nil
	return describePermissions(c, spec, image, dataRoot)
}

func describePermissions(c Candidate, spec map[string]any, image, dataRoot string) (Candidate, error) {
	controls, validControls := ModConfigurationAliases(spec)
	for i := range c.Permissions {
		p := &c.Permissions[i]
		a, known := Lookup(p.Action)
		if !known {
			return c, fmt.Errorf("unknown template action %s", p.Action)
		}
		if err := ValidateLocalSelector(p.Action, p.Selector); err != nil {
			return c, err
		}
		meaning := map[string]any{"action": a.ID, "selector": p.Selector, "requires": a.Required, "check": a.Check, "viewField": a.ViewField}
		var command CommandMapping
		if a.Check != "" || p.Selector != (Selector{}) {
			meaning["game"] = spec["game"]
			meaning["image"] = image
			meaning["dataRoot"] = dataRoot
			for _, k := range []string{"command", "args", "env", "consoleMode", "rcon", "security", "agent", "configFiles"} {
				if v, ok := spec[k]; ok {
					meaning[k] = v
				}
			}
			caps, _ := spec["capabilities"].(map[string]any)
			switch {
			case p.Action == "actions.run":
				meaning["implementation"] = actionEntry(caps["actions"], p.Selector.ActionID)
				cmd, _ := meaning["implementation"].(map[string]any)
				command = ClassifyNamedCommand(spec, cmd)
				command.bindCommand(meaning, spec, cmd, a.Required)
			case p.Action == "metrics.view":
				status, _ := caps["status"].(map[string]any)
				meaning["implementation"] = definitionEntry(status["metrics"], "id", p.Selector.Field)
				if metricRequiresPlayerCount(spec, meaning["implementation"]) {
					meaning["requires"] = append(slices.Clone(a.Required), "players.count")
				}
			case strings.HasPrefix(p.Action, "settings.game.") || strings.HasPrefix(p.Action, "settings.environment."):
				field, _ := definitionEntry(spec["configSchema"], "name", p.Selector.Field).(map[string]any)
				if field == nil {
					return c, fmt.Errorf("missing or ambiguous config field for %s", p.ID)
				}
				if target := field["target"]; strings.HasPrefix(p.Action, "settings.environment.") && target != nil && target != "" && target != "env" {
					return c, fmt.Errorf("invalid environment target for %s", p.ID)
				}
				meaning["implementation"] = field
				if !validControls {
					return c, fmt.Errorf("invalid content mapping for %s", p.ID)
				}
				rule := controls[p.Selector.Field]
				if control := rule.Control(); control != "" {
					meaning["contentControl"] = control
				}
				if rule.Credential() {
					meaning["credential"] = true
				}
			case strings.HasPrefix(p.Action, "files."), strings.HasPrefix(p.Action, "content."):
				meaning["storage"] = spec["storage"]
				meaning["loaders"] = contentImplementation(caps)
				if strings.HasPrefix(p.Action, "content.") && meaning["loaders"] == nil {
					return c, fmt.Errorf("missing content capability for %s", p.ID)
				}
			case strings.HasPrefix(p.Action, "players.") || strings.HasPrefix(p.Action, "allowlist."):
				meaning["implementation"] = caps["players"]
			}
			if impl, expected := meaning["implementation"]; expected && impl == nil {
				return c, fmt.Errorf("missing implementation for template permission %s", p.ID)
			}
		}
		data, err := json.Marshal(meaning)
		if err != nil {
			return c, fmt.Errorf("encode permission meaning: %w", err)
		}
		sum := sha256.Sum256(data)
		p.Definition = "sha256:" + hex.EncodeToString(sum[:])
		// Only expose the reviewed projection. In particular, environment
		// values, rendered config files, and backing credentials participate
		// in the hash but are never returned to a preview.
		p.Meaning = map[string]any{"action": a.ID, "selector": p.Selector, "requires": meaning["requires"], "check": a.Check, "viewField": a.ViewField}
		if p.Action == "actions.run" {
			cmd, _ := meaning["implementation"].(map[string]any)
			p.Meaning["transport"] = command.Transport
			p.Meaning["requires"] = command.prerequisites(a.Required)
			p.Meaning["classified"] = command.Supported
			p.Meaning["danger"] = cmd["danger"]
			p.Meaning["commandId"] = p.Selector.ActionID
		}
	}
	return c, nil
}
