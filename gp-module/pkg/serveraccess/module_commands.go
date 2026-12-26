package serveraccess

import (
	"regexp"
	"strings"
)

var (
	moduleVerb     = regexp.MustCompile(`^[/#!]?[A-Za-z][A-Za-z0-9_-]*([.:][A-Za-z][A-Za-z0-9_-]*)?$`)
	moduleName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	moduleLiteral  = regexp.MustCompile(`^[-A-Za-z0-9_.:/]+$`)
	moduleArgument = regexp.MustCompile(`^\{\{\.Params\.([A-Za-z_][A-Za-z0-9_]*)\}\}(\.0)?$`)
)

// moduleCommand recognizes a limited syntax for installed game actions. A
// fixed verb alone cannot establish the behavior of a game or plugin. Callers
// still need to authorize the exact reviewed definition and any extra effect.
func moduleCommand(spec, action map[string]any, original CommandMapping) CommandMapping {
	game, _ := spec["game"].(string)
	id, _ := action["id"].(string)
	if game == "" || game != strings.TrimSpace(game) || id == "" || id != strings.TrimSpace(id) {
		return original
	}
	switch original.Transport {
	case "rcon":
		rcon, _ := spec["rcon"].(map[string]any)
		protocol, _ := rcon["protocol"].(string)
		if protocol == "" || protocol != strings.TrimSpace(protocol) || strings.EqualFold(protocol, "none") {
			return original
		}
	case "stdin":
		if ConsoleMode(spec) != "pty" {
			return original
		}
	default:
		return original
	}

	params := make(map[string]map[string]any)
	if raw, present := action["params"]; present {
		list, ok := raw.([]any)
		if !ok {
			return original
		}
		for _, entry := range list {
			param, _ := entry.(map[string]any)
			name, _ := param["name"].(string)
			if !moduleName.MatchString(name) || params[name] != nil {
				return original
			}
			params[name] = param
		}
	}

	single, hasSingle := action["command"]
	sequence, hasSequence := action["commands"]
	if hasSingle == hasSequence {
		return original
	}
	lines, _ := sequence.([]any)
	if hasSingle {
		lines = []any{single}
	}
	if len(lines) == 0 {
		return original
	}
	effect := ""
	for _, entry := range lines {
		line, _ := entry.(string)
		next, ok := moduleLine(game, line, params)
		if !ok || (next != "" && effect != "" && next != effect) {
			return original
		}
		if next != "" {
			effect = next
		}
	}
	return CommandMapping{Transport: original.Transport, Effect: effect, Supported: true}
}

func moduleLine(game, line string, params map[string]map[string]any) (string, bool) {
	// Only these complete expressions may bypass the simple verb grammar.
	if game == "dont-starve-together" {
		switch line {
		case "c_save()", "c_regenerateworld()":
			return "", true
		case `c_announce("{{.Params.message}}")`:
			return "", params["message"] != nil
		case "c_rollback({{.Params.days}})":
			return "", params["days"]["type"] == "int"
		case `TheWorld:PushEvent("ms_setseason", "{{.Params.season}}")`:
			return "", params["season"] != nil
		default:
			return "", false
		}
	}
	if game == "terraria" && line == "{{.Params.time}}" {
		return "", terrariaTime(params["time"])
	}

	verb, args, hasArgs := strings.Cut(line, " ")
	if !moduleVerb.MatchString(verb) {
		return "", false
	}
	if hasArgs {
		for _, arg := range strings.Split(args, " ") {
			if len(arg) >= 2 && arg[0] == '"' && arg[len(arg)-1] == '"' {
				arg = arg[1 : len(arg)-1]
			}
			if moduleLiteral.MatchString(arg) {
				continue
			}
			match := moduleArgument.FindStringSubmatch(arg)
			if match == nil || params[match[1]] == nil {
				return "", false
			}
		}
	}

	// Sensitive forms must match exactly, including their argument layout.
	switch line {
	case "stop":
		return "power.stop", true
	case "restart", `restart {{.Params.seconds}} "{{.Params.message}}"`, "announcerestart {{.Params.minutes}}", "cancelshutdown":
		return "power.restart", true
	case "exec {{.Params.cfg}}", "op {{.Params.player}}", "deop {{.Params.player}}", "mute {{.Params.player}}", "/mute {{.Params.player}}":
		return "console.send", true
	case "bot_kick":
		return "", true
	}
	return "", !reservedModuleVerb(verb)
}

// Check both the normalized verb and its components so a prefix, namespace or
// spelling variant cannot turn a protected command into an ordinary action.
func reservedModuleVerb(verb string) bool {
	verb = strings.ToLower(strings.TrimLeft(verb, "/#!"))
	parts := strings.FieldsFunc(verb, func(r rune) bool {
		return r == ':' || r == '.' || r == '-' || r == '_'
	})
	for _, word := range append(parts, strings.Join(parts, "")) {
		if canonicalCommandEffect(word) != "" {
			return true
		}
		switch word {
		case "banip", "pardonip", "svshutdown", "cancelshutdown", "op", "deop", "mute", "unmute",
			"list", "listplayers", "players", "listbans", "roster", "stats", "status", "playerlist", "getplayerlist",
			"allowlist", "whitelist", "execute", "alias", "rcon", "eval", "script", "exec", "macro", "vstr", "bind",
			"execifexists", "lua", "runcommand", "dispatchcommand", "sendcommand", "cmd", "call",
			"function", "schedule", "c", "sc", "command", "silentcommand", "commands", "users", "banlist", "bans",
			"listpids", "listadmins", "admins", "listplayersids", "showplayers", "saveconfig", "luarun", "dofile",
			"loadstring", "run", "servercommand", "rconcommand", "serverexec", "concommand", "setconvar",
			"execwithwhitelist", "execasync", "kickall", "removeip", "addip", "forcekick":
			return true
		}
	}
	return false
}

func terrariaTime(param map[string]any) bool {
	values, _ := param["enum"].([]any)
	if param["type"] != "enum" || len(values) == 0 {
		return false
	}
	allowed := make(map[string]bool)
	for _, raw := range values {
		value, _ := raw.(string)
		switch value {
		case "dawn", "noon", "dusk", "midnight":
			allowed[value] = true
		default:
			return false
		}
	}
	if raw, present := param["default"]; present {
		value, _ := raw.(string)
		return allowed[value]
	}
	return true
}
