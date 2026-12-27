package access

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (s Server) consoleMode() string {
	return sa.ConsoleMode(s.templateSpec)
}

// SameCommand compares the implementation about to run with the authorized snapshot.
func (s Server) SameCommand(tmpl *unstructured.Unstructured, id string) bool {
	if tmpl == nil || tmpl.GetDeletionTimestamp() != nil ||
		s.templateUID != "" && string(tmpl.GetUID()) != s.templateUID ||
		s.moduleUID != "" && kube.InstalledModuleUID(tmpl) != s.moduleUID {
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
// Execution requires separate authorization for the current definition.
func (s Server) NamedCommand(id string) (effect string, supported bool) {
	command := sa.ClassifyNamedCommand(s.templateSpec, s.commandEntry(id))
	return command.Effect, command.Supported
}

func (s Server) commandEntry(id string) map[string]any {
	caps, _ := s.templateSpec["capabilities"].(map[string]any)
	actions, _ := caps["actions"].([]any)
	var matched map[string]any
	for _, raw := range actions {
		a, _ := raw.(map[string]any)
		if a["id"] != id {
			continue
		}
		if matched != nil {
			return nil
		}
		matched = a
	}
	return matched
}

func (s Server) consoleRequest() Request {
	op := Projection("console.send")
	if s.consoleMode() == "pty" {
		op = sa.Operation{Transport: "WebSocket", Name: "/ws/servers/{name}/console-pty"}
	}
	return Request{Action: "console.send", Operation: op}
}

func (s Server) gameGate(r Request) ([]Request, bool) {
	protocol, _, _ := unstructured.NestedString(s.templateSpec, "rcon", "protocol")
	hasRcon := protocol != "" && protocol != "none"
	players, _, _ := unstructured.NestedMap(s.templateSpec, "capabilities", "players")
	switch r.Action {
	case "metrics.view":
		m, proof := s.MetricImplementation(r.Selector.Field)
		if !hasRcon || r.Selector.Definition == "" || proof == "" {
			return nil, false
		}
		game, _ := s.templateSpec["game"].(string)
		if m.RequiresPlayerCount(game, protocol) {
			return []Request{{Action: "players.count", Operation: Projection("players.count")}}, true
		}
		return nil, true
	case "players.count":
		// The agent reports unknown counts (-1) even on modules without a query.
		return nil, s.templateSpec != nil
	case "players.roster":
		return nil, hasRcon
	case "players.operators":
		// Minecraft Java modules older than players.operators declare nothing.
		file, _, _ := unstructured.NestedString(players, "operators", "file")
		return nil, file != "" || s.templateSpec["game"] == "minecraft-java"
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
		if effect == "console.send" {
			return []Request{s.consoleRequest()}, true
		}
		if effect != "" {
			op := r.Operation
			if !isModeration(effect) {
				op = Projection(effect)
			}
			return []Request{{Action: effect, Operation: op}}, true
		}
		return nil, true
	}
	return nil, false
}

func (s Snapshot) commandAuthorized(server *Server, sel sa.Selector) bool {
	return s.currentCommand(server, sel) && (s.reviewedCommand(sel) || s.PrimaryAdmin && server.installedCommands())
}

func (s Snapshot) currentCommand(server *Server, sel sa.Selector) bool {
	if server != nil {
		got, want := server.Target, s.Target
		if got.Cluster != want.Cluster || got.RegistrationUID != want.RegistrationUID ||
			got.Namespace != want.Namespace || got.NamespaceUID != want.NamespaceUID ||
			got.Name != want.Name || got.UID != want.UID || got.Template != want.Template {
			return false
		}
		current := server.Request("actions.run", sa.Selector{ActionID: sel.ActionID}, Projection("actions.run"))
		if sel.Definition == "" || current.Selector != sel {
			return false
		}
	}
	return true
}

func (s *Server) installedCommands() bool {
	return s != nil && s.moduleUID != "" && s.templateUID != "" &&
		s.Candidate.Identity != "" && s.Candidate.Identity == s.Target.Template
}

func (s Snapshot) individualQuickAction(sel sa.Selector) bool {
	_, found := s.approved[sa.QuickActionID(sel.ActionID)]
	return found && !sa.ReviewedCommand(sel)
}

func (s Snapshot) reviewedCommand(sel sa.Selector) bool {
	if sa.ReviewedCommand(sel) {
		return true
	}
	if s.individualQuickAction(sel) {
		// An optional quick action must not install a Players-tab fallback
		// for everyone with the corresponding moderation permission.
		return len(s.sources(Request{Action: "actions.run", Selector: sel, Operation: Projection("actions.run")})) != 0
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

// MetricImplementation identifies the exact readout the running agent must
// have compiled. An ID alone cannot identify a command or its extraction rule.
func (s Server) MetricImplementation(id string) (sa.StatusMetric, string) {
	var binding metricBinding
	if s.metrics != nil {
		binding = s.metrics()[id]
		// Keep the cached declaration immutable alongside its proof.
		if binding.metric.Performance != nil {
			performance := *binding.metric.Performance
			if performance.DegradedThreshold != nil {
				threshold := *performance.DegradedThreshold
				performance.DegradedThreshold = &threshold
			}
			binding.metric.Performance = &performance
		}
	} else {
		binding = metricBindings(s.templateSpec)[id]
	}
	return binding.metric, binding.proof
}

type metricBinding struct {
	metric sa.StatusMetric
	proof  string
}

func metricBindings(spec map[string]any) map[string]metricBinding {
	rows, _, _ := unstructured.NestedSlice(spec, "capabilities", "status", "metrics")
	if len(rows) == 0 || len(rows) > sa.MaxStatusMetrics {
		return nil
	}
	game, _, _ := unstructured.NestedString(spec, "game")
	protocol, _, _ := unstructured.NestedString(spec, "rcon", "protocol")
	out := make(map[string]metricBinding, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		_, seen := out[id]
		out[id] = metricBinding{}
		if seen || id == "" {
			continue
		}
		var m sa.StatusMetric
		data, err := json.Marshal(row)
		if err == nil && strictjson.Decode(data, &m) && m.ID == id {
			if proof := m.Definition(game, protocol); proof != "" {
				out[id] = metricBinding{metric: m, proof: proof}
			}
		}
	}
	return out
}

// Compute dispatch definitions once for this review's immutable server.
// Keep the original gates and all live dispatch checks independent.
func (g Gates) forPublicationReview() Gates {
	if g.server == nil {
		return g
	}
	s := *g.server
	ids := s.CommandIDs()
	commands := make(map[sa.Selector]sa.Selector, len(ids))
	for _, id := range ids {
		sel := sa.Selector{ActionID: id}
		commands[sel] = s.Request("actions.run", sel, Projection("actions.run")).Selector
	}
	s.reviewCommands = commands
	g.server = &s
	return g
}

// CommandIDs lists the module's candidate action IDs for permission checks.
func (s Server) CommandIDs() []string {
	return s.capabilityIDs("capabilities", "actions")
}

func (s Server) capabilityIDs(path ...string) []string {
	var ids []string
	raw, _, _ := unstructured.NestedFieldNoCopy(s.templateSpec, path...)
	rows, _ := raw.([]any)
	for _, m := range rows {
		row, _ := m.(map[string]any)
		id, _ := row["id"].(string)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
