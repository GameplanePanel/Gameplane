package serveraccess

import (
	"fmt"
	"slices"
	"strings"
)

// CommandMapping describes the transport and additional canonical permission
// for one named action. A recognized command still needs an effective grant.
type CommandMapping struct {
	Transport string
	Effect    string
	Supported bool
}

// ConsoleMode resolves the same explicit or protocol-derived mode used for
// console input and for named actions sent to the game's standard input.
func ConsoleMode(spec map[string]any) string {
	if mode, _ := spec["consoleMode"].(string); mode != "" {
		return mode
	}
	rcon, _ := spec["rcon"].(map[string]any)
	protocol, _ := rcon["protocol"].(string)
	switch protocol {
	case "", "none":
		return "none"
	case "cli":
		return "pty"
	default:
		return "rcon"
	}
}

// The same optional booleans control how a command is presented and
// confirmed. Arbitrary template values must never enter an approval.
func validActionFlags(action map[string]any) bool {
	for _, key := range []string{"confirm", "danger"} {
		if raw, present := action[key]; present {
			if _, ok := raw.(bool); !ok {
				return false
			}
		}
	}
	return true
}

// ClassifyNamedCommand is shared by approval previews and dispatch. The
// caller must resolve a unique action ID on the effective template first.
func ClassifyNamedCommand(spec, action map[string]any) CommandMapping {
	if !validActionFlags(action) {
		return CommandMapping{}
	}
	// Additional mappings must be handled here, outside the frozen set
	// used by bindCommand to recognize previously approved semantics.
	original := originalCommandMapping(spec, action)
	if original.Supported {
		return original
	}
	return moduleCommand(spec, action, original)
}

func originalCommandMapping(spec, action map[string]any) CommandMapping {
	rcon, _ := spec["rcon"].(map[string]any)
	protocol, _ := rcon["protocol"].(string)
	hasRCON := protocol != "" && protocol != "none"
	transport, valid := action["transport"].(string)
	if !valid && action["transport"] != nil {
		return CommandMapping{}
	}
	if transport == "" {
		transport = "stdin"
		if hasRCON {
			transport = "rcon"
		}
	}
	m := CommandMapping{Transport: transport}
	id, _ := action["id"].(string)
	if id == "" || action["commands"] != nil ||
		transport == "stdin" && ConsoleMode(spec) != "pty" ||
		transport == "rcon" && !hasRCON || transport != "rcon" && transport != "stdin" {
		return m
	}
	if IsVintageStoryPlayerCount(spec, action) {
		m.Effect, m.Supported = "players.count", true
		return m
	}
	command, _ := action["command"].(string)
	m.Effect, m.Supported = originalCommandEffect(command)
	return m
}

// These exact command texts already enforced their canonical operations in
// the initial Spec 039 dispatcher. Keep this set frozen for digest compatibility.
func originalCommandEffect(command string) (string, bool) {
	switch command {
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

// ValidateCommandReference rejects canonical operations disguised as metrics
// or as ordinary buttons. Only the three original slash commands already had
// an independent moderation gate and were valid named declarations.
func ValidateCommandReference(command string, singleAction bool) error {
	if strings.TrimSpace(command) == "" {
		return fmt.Errorf("selected action has an empty backing command")
	}
	_, known := originalCommandEffect(command)
	if singleAction && known && strings.HasPrefix(command, "/") {
		return nil
	}
	// Inspect every statement. Allowing a conventional prefix here never
	// makes that alias an executable command in the exact classifier.
	for _, statement := range commandStatements(command) {
		parts := strings.Fields(statement)
		if len(parts) == 0 {
			continue
		}
		verb := strings.TrimLeft(strings.ToLower(parts[0]), "/#!")
		if effect := canonicalCommandEffect(verb); effect != "" {
			return fmt.Errorf("command requires independently classified canonical effect %s", effect)
		}
		if !singleAction {
			switch verb {
			case "mp_pause_match", "mp_unpause_match", "say", "adminbroadcast", "save-all":
				return fmt.Errorf("game command requires a single named action")
			}
		}
	}
	return nil
}

func commandStatements(command string) []string {
	return strings.FieldsFunc(command, func(r rune) bool {
		return r == ';' || r == '\n' || r == '\r' || r == '&' || r == '|'
	})
}

func canonicalCommandEffect(verb string) string {
	switch verb {
	case "kick", "kickid", "kickplayer", "kickuser", "adminkick":
		return "players.kick"
	case "ban", "banid", "ban-ip", "banplayer", "banuser", "adminban":
		return "players.ban"
	case "unban", "pardon", "pardon-ip", "unbanplayer", "unbanuser":
		return "players.unban"
	case "shutdown", "sv_shutdown":
		return "power.restart or power.stop"
	case "stop", "quit", "doexit":
		return "power.stop"
	case "restart", "announcerestart":
		return "power.restart"
	}
	return ""
}

// bindCommand preserves the definitions of unchanged implementations. The
// existing digest already includes the exact action, parameters, explicit
// transport, RCON configuration and console mode. A newly supported mapping
// or a changed effect on identical command text must bind its own authority.
func (m CommandMapping) bindCommand(meaning, spec, action map[string]any, required []string) {
	if !m.Supported {
		return
	}
	if m != originalCommandMapping(spec, action) {
		meaning["commandMapping"] = m
	} else if m.Effect == "players.count" {
		// Preserve the post-classification Vintage Story definition.
		meaning["requires"] = append(slices.Clone(required), m.Effect)
	}
}

// Add only unconditional prerequisites. For example, the live roster check
// for banning a connected player depends on the selected target.
func (m CommandMapping) prerequisites(required []string) []string {
	if m.Effect == "" {
		return required
	}
	out := append(slices.Clone(required), m.Effect)
	effect, _ := Lookup(m.Effect)
	for _, id := range effect.Required {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
