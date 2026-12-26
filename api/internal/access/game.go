package access

import (
	"slices"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (s Server) consoleMode() string {
	mode, _, _ := unstructured.NestedString(s.templateSpec, "consoleMode")
	if mode != "" {
		return mode
	}
	protocol, _, _ := unstructured.NestedString(s.templateSpec, "rcon", "protocol")
	switch protocol {
	case "", "none":
		return "none"
	case "cli":
		return "pty"
	default:
		return "rcon"
	}
}

// SameCommand compares the implementation about to run with the authorized snapshot.
func (s Server) SameCommand(tmpl *unstructured.Unstructured, id string) bool {
	if tmpl == nil {
		return false
	}
	spec, ok, err := unstructured.NestedMap(tmpl.Object, "spec")
	if !ok || err != nil {
		return false
	}
	sel := sa.Selector{ActionID: id}
	actual, err := sa.BundledDefinition(spec, s.image, s.dataRoot, "actions.run", sel)
	return err == nil && actual == s.Request("actions.run", sel, Projection("actions.run")).Selector.Definition
}

// NamedCommand identifies the canonical effects of an exact supported command.
// The command must separately match a current selected and approved definition.
func (s Server) NamedCommand(id string) (effect string, supported bool) {
	actions, _, _ := unstructured.NestedSlice(s.templateSpec, "capabilities", "actions")
	var matched map[string]any
	for _, raw := range actions {
		a, _ := raw.(map[string]any)
		if a["id"] != id {
			continue
		}
		if matched != nil {
			return "", false
		}
		matched = a
	}
	if matched == nil || matched["commands"] != nil {
		return "", false
	}
	transport, _ := matched["transport"].(string)
	protocol, _, _ := unstructured.NestedString(s.templateSpec, "rcon", "protocol")
	if transport == "" {
		if protocol != "" && protocol != "none" {
			transport = "rcon"
		} else {
			transport = "stdin"
		}
	}
	if transport == "stdin" && s.consoleMode() != "pty" || transport == "rcon" && (protocol == "" || protocol == "none") || transport != "rcon" && transport != "stdin" {
		return "", false
	}
	if sa.IsVintageStoryPlayerCount(s.templateSpec, matched) {
		return "players.count", true
	}
	cmd, _ := matched["command"].(string)
	switch cmd {
	case "mp_pause_match", "mp_unpause_match", `say "{{.Params.message}}"`, "say {{.Params.message}}", "save-all flush", "AdminBroadcast {{.Params.message}}":
		return "", true
	case "shutdown {{.Params.seconds}} {{.Params.message}}":
		return "power.restart", true
	case "kick {{.Params.player}}", "/kick {{.Params.player}} {{.Params.reason}}":
		return "players.kick", true
	case "ban {{.Params.player}}", "/ban {{.Params.player}} {{.Params.reason}}":
		return "players.ban", true
	case "pardon {{.Params.player}}", "/unban {{.Params.player}}":
		return "players.unban", true
	}
	return "", false
}

func (s Server) gameGate(r Request) ([]Request, bool) {
	protocol, _, _ := unstructured.NestedString(s.templateSpec, "rcon", "protocol")
	hasRcon := protocol != "" && protocol != "none"
	players, _, _ := unstructured.NestedMap(s.templateSpec, "capabilities", "players")
	switch r.Action {
	case "metrics.view":
		return nil, hasRcon && r.Selector.Definition != ""
	case "players.count":
		// The agent reports unknown counts (-1) even on modules without a query.
		return nil, s.templateSpec != nil
	case "players.roster":
		return nil, hasRcon
	case "players.operators":
		return nil, s.templateSpec["game"] == "minecraft-java"
	case "players.bans":
		command, _, _ := unstructured.NestedString(players, "banList", "command")
		return nil, hasRcon && command != ""
	case "players.identityDetails":
		list := "players.roster"
		if strings.HasSuffix(r.Operation.Name, "/banned") {
			list = "players.bans"
		}
		if strings.HasSuffix(r.Operation.Name, "/operators") {
			list = "players.operators"
		}
		if strings.HasSuffix(r.Operation.Name, "/whitelist") {
			list = "allowlist.view"
		}
		return []Request{{Action: list, Operation: Projection(list)}}, true
	case "players.kick", "players.ban", "players.unban":
		if strings.HasSuffix(r.Operation.Name, "/actions/run") {
			return nil, true
		}
		cmd, _ := players[strings.TrimPrefix(r.Action, "players.")].(string)
		return nil, hasRcon && cmd != ""
	case "allowlist.view", "allowlist.add", "allowlist.remove":
		field := "list"
		if r.Action != "allowlist.view" {
			field = strings.TrimPrefix(r.Action, "allowlist.")
		}
		command, _, _ := unstructured.NestedString(players, "whitelist", field)
		return nil, hasRcon && command != ""
	case "actions.run":
		effect, ok := s.NamedCommand(r.Selector.ActionID)
		if !ok || r.Selector.Definition == "" {
			return nil, false
		}
		if effect != "" {
			op := r.Operation
			if effect == "power.restart" || effect == "players.count" {
				op = Projection(effect)
			}
			return []Request{{Action: effect, Operation: op}}, true
		}
		return nil, true
	}
	return nil, false
}

func (s Snapshot) reviewedCommand(sel sa.Selector) bool {
	if sa.ReviewedCommand(sel) {
		return true
	}
	for _, p := range s.approved {
		if p.grant.Action != "actions.run" {
			continue
		}
		for _, candidate := range p.grant.Selectors {
			if candidate.ActionID == sel.ActionID && candidate.Template == s.Target.Template && sel.Template == s.Target.Template {
				return true
			}
		}
	}
	return false
}

// MetricIDs returns the finite declared selectors. Each readout must be
// authorized before returning its display label, value or unit.
func (s Server) MetricIDs() []string {
	return s.capabilityIDs("capabilities", "status", "metrics")
}

// CommandIDs lists the module's candidate action IDs for permission checks.
func (s Server) CommandIDs() []string {
	return s.capabilityIDs("capabilities", "actions")
}

func (s Server) capabilityIDs(path ...string) []string {
	var ids []string
	rows, _, _ := unstructured.NestedSlice(s.templateSpec, path...)
	for _, m := range rows {
		row, _ := m.(map[string]any)
		id, _ := row["id"].(string)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
