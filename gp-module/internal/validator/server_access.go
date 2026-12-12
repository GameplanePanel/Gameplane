package validator

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/GameplanePanel/gameplane/gp-module/internal/common"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

var accessLocalID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type localSelector struct {
	ActionID string `yaml:"actionId"`
	Field    string `yaml:"field"`
	Path     string `yaml:"path"`
	Mode     string `yaml:"mode"`
}

type localPermission struct {
	ID       string         `yaml:"id"`
	Action   string         `yaml:"action"`
	Selector *localSelector `yaml:"selector"`
}

type baseContribution struct {
	BaseRole    string   `yaml:"baseRole"`
	Permissions []string `yaml:"permissions"`
}

type localRole struct {
	ID          string   `yaml:"id"`
	DisplayName string   `yaml:"displayName"`
	Permissions []string `yaml:"permissions"`
}

type declarations struct {
	Permissions         []localPermission  `yaml:"permissions"`
	BaseAdditions       []baseContribution `yaml:"baseRoleAdditions"`
	BaseRecommendations []baseContribution `yaml:"baseRoleRecommendations"`
	Roles               []localRole        `yaml:"roles"`
}

func validateServerAccess(root *yaml.Node) []Finding {
	n := common.FindNode(root, "spec.serverAccess")
	if n == nil {
		return nil
	}
	var findings []Finding
	problem := func(field string, err error) {
		location := common.FindNode(n, field)
		if location == nil {
			location = n
		}
		path := "spec.serverAccess"
		if field != "" {
			path += "." + field
		}
		findings = append(findings, Finding{Level: SeverityError, RuleID: RuleTemplateSchemaViolation,
			File: "template.yaml", Line: location.Line, Column: location.Column, Field: path,
			Message: err.Error(), Remediation: "Use an enumerated server action and references declared by this template."})
	}
	var d declarations
	data, err := yaml.Marshal(n)
	if err != nil {
		problem("", fmt.Errorf("encode permission declarations: %w", err))
		return findings
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&d); err != nil {
		problem("", fmt.Errorf("invalid permission declarations: %w", err))
		return findings
	}
	if n.Kind != yaml.MappingNode || len(d.Permissions) > 256 || len(d.Roles) > 64 {
		problem("", fmt.Errorf("expected a declaration object with at most 256 permissions and 64 roles"))
		return findings
	}
	perms := make(map[string]localPermission, len(d.Permissions))
	for i, p := range d.Permissions {
		field := fmt.Sprintf("permissions[%d]", i)
		if _, exists := perms[p.ID]; exists {
			problem(field, fmt.Errorf("duplicate permission %q", p.ID))
		}
		perms[p.ID] = p
		if err := validateLocalPermission(root, p); err != nil {
			problem(field, err)
		}
	}
	for _, collection := range []struct {
		field string
		bases []baseContribution
	}{{"baseRoleAdditions", d.BaseAdditions}, {"baseRoleRecommendations", d.BaseRecommendations}} {
		seen := map[string]bool{}
		for i, base := range collection.bases {
			field := fmt.Sprintf("%s[%d]", collection.field, i)
			switch {
			case !serveraccess.IsBaseRole(base.BaseRole):
				problem(field, fmt.Errorf("unknown base role %q", base.BaseRole))
			case seen[base.BaseRole]:
				problem(field, fmt.Errorf("duplicate base role %q", base.BaseRole))
			default:
				if err := validateLocalRefs(base.Permissions, perms, base.BaseRole); err != nil {
					problem(field, err)
				}
			}
			seen[base.BaseRole] = true
		}
	}
	roles := map[string]bool{}
	for i, r := range d.Roles {
		field := fmt.Sprintf("roles[%d]", i)
		switch {
		case !accessLocalID.MatchString(r.ID), strings.TrimSpace(r.DisplayName) == "", len([]rune(r.DisplayName)) > 128:
			problem(field, fmt.Errorf("invalid role ID or display name for %q", r.ID))
		case roles[r.ID]:
			problem(field, fmt.Errorf("duplicate role %q", r.ID))
		default:
			if err := validateLocalRefs(r.Permissions, perms, ""); err != nil {
				problem(field, err)
			}
		}
		roles[r.ID] = true
	}
	return findings
}

// ValidateAccessSpec validates only declarations against the effective template.
// The API uses the same offline checks before offering a permission set for review.
func ValidateAccessSpec(spec map[string]any) ([]Finding, error) {
	var n yaml.Node
	if err := n.Encode(map[string]any{"spec": spec}); err != nil {
		return nil, fmt.Errorf("encode effective template: %w", err)
	}
	return validateServerAccess(&n), nil
}

func validateLocalRefs(refs []string, perms map[string]localPermission, base string) error {
	if len(refs) == 0 || len(refs) > 256 {
		return fmt.Errorf("permission references cannot be empty or exceed 256 entries")
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		p, ok := perms[ref]
		if !ok {
			return fmt.Errorf("unknown local permission %q", ref)
		}
		if seen[ref] {
			return fmt.Errorf("duplicate permission reference %q", ref)
		}
		if base != "" && !fitsBase(base, p.Action) {
			return fmt.Errorf("%s exceeds the duties of %s", ref, base)
		}
		seen[ref] = true
	}
	return nil
}

// fitsBase checks the canonical duty. Approval must also review the actual
// backing command, field sensitivity, and consumption of each selected path.
func fitsBase(base, action string) bool {
	if base == "administrator" {
		return true
	}
	switch action {
	case "server.view", "events.view", "metrics.view", "players.count":
		return true
	case "power.start", "power.stop", "power.restart", "power.wake", "logs.live", "logs.history", "console.send", "actions.run":
		return base == "power-user" || base == "operator"
	case "files.stat", "files.list", "files.create", "files.read", "files.write", "files.mkdir",
		"settings.game.view", "settings.game.edit", "settings.general.view", "settings.general.edit":
		return base == "operator"
	}
	return false
}

func validateLocalPermission(root *yaml.Node, p localPermission) error {
	if !accessLocalID.MatchString(p.ID) {
		return fmt.Errorf("invalid template permission ID %q", p.ID)
	}
	a, ok := serveraccess.Lookup(p.Action)
	if !ok || p.Action == "members.invite" || p.Action == "members.edit" || p.Action == "members.remove" {
		return fmt.Errorf("template cannot declare action %q", p.Action)
	}
	if p.Selector == nil {
		if a.SelectorKind != serveraccess.NoSelector {
			return fmt.Errorf("%s requires an explicit selector", p.Action)
		}
		return nil
	}
	s := p.Selector
	if a.SelectorKind == serveraccess.NoSelector {
		return fmt.Errorf("%s does not accept a selector", p.Action)
	}
	if err := serveraccess.ValidateLocalSelector(p.Action, serveraccess.Selector{
		ActionID: s.ActionID, Field: s.Field, Path: s.Path, Mode: s.Mode,
	}); err != nil {
		return fmt.Errorf("invalid selector for %s: %w", p.Action, err)
	}
	switch {
	case p.Action == "actions.run":
		n := templateEntry(root, "spec.capabilities.actions", "id", s.ActionID)
		if n == nil {
			return fmt.Errorf("named action %q is missing or ambiguous", s.ActionID)
		}
		return checkCanonicalCommand(n)
	case strings.HasPrefix(p.Action, "settings.game."):
		if templateEntry(root, "spec.configSchema", "name", s.Field) == nil {
			return fmt.Errorf("config key %q is missing or ambiguous", s.Field)
		}
	case a.SelectorKind == serveraccess.PathSelector:
		configs := common.FindNode(root, "spec.configFiles")
		if configs != nil {
			for _, file := range configs.Content {
				f := common.FindNode(file, "path")
				if f != nil && (f.Value == s.Path || s.Mode == "subtree" && strings.HasPrefix(f.Value, s.Path+"/")) {
					return fmt.Errorf("path selector includes managed config %q", f.Value)
				}
			}
		}
	}
	return nil
}

func templateEntry(root *yaml.Node, collection, key, value string) *yaml.Node {
	n := common.FindNode(root, collection)
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	var match *yaml.Node
	for _, item := range n.Content {
		entry := common.FindNode(item, key)
		if entry != nil && entry.Value == value {
			if match != nil {
				return nil
			}
			match = item
		}
	}
	return match
}

// Reject known canonical effects in a named-only proposal. Passing this
// authoring check never classifies or approves an unfamiliar command.
func checkCanonicalCommand(n *yaml.Node) error {
	var commands []string
	if one := common.FindNode(n, "command"); one != nil {
		commands = append(commands, one.Value)
	}
	if many := common.FindNode(n, "commands"); many != nil {
		for _, entry := range many.Content {
			commands = append(commands, entry.Value)
		}
	}
	if len(commands) == 0 {
		return fmt.Errorf("selected action has no backing command")
	}
	for _, cmd := range commands {
		parts := strings.Fields(cmd)
		if len(parts) == 0 {
			return fmt.Errorf("selected action has an empty backing command")
		}
		var effect string
		switch strings.ToLower(parts[0]) {
		case "kick", "kickid":
			effect = "players.kick"
		case "ban", "banid", "ban-ip":
			effect = "players.ban"
		case "unban", "pardon", "pardon-ip":
			effect = "players.unban"
		case "shutdown":
			effect = "power.restart or power.stop"
		}
		if effect != "" {
			return fmt.Errorf("named action requires independently classified canonical effect %s", effect)
		}
	}
	return nil
}
