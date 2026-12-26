package access

import (
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func isModeration(id string) bool {
	return id == "players.kick" || id == "players.ban" || id == "players.unban"
}

// MappedModeration resolves one currently approved command for a common game verb.
// The native transport takes precedence. A Block on the underlying command or
// ambiguous implementations make a named-command fallback unavailable.
func (s Snapshot) MappedModeration(srv Server, id string) string {
	if !isModeration(id) {
		return ""
	}
	if _, native := srv.gameGate(Request{Action: id, Operation: Projection(id)}); native {
		return ""
	}
	actions, _, _ := unstructured.NestedSlice(srv.templateSpec, "capabilities", "actions")
	chosen := ""
	for _, raw := range actions {
		row, _ := raw.(map[string]any)
		name, _ := row["id"].(string)
		if name == "" {
			continue
		}
		effect, ok := srv.NamedCommand(name)
		if !ok || effect != id {
			continue
		}
		req := srv.Request("actions.run", sa.Selector{ActionID: name}, Projection("actions.run"))
		if req.Selector.Definition == "" || !s.commandAuthorized(&srv, req.Selector) || len(s.blockSources(req)) > 0 {
			continue
		}
		if chosen != "" {
			return ""
		}
		chosen = name
	}
	return chosen
}
