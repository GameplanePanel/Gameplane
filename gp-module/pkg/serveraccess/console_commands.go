package serveraccess

import "strings"

// ConsoleEffects identifies explicit Blocks that also apply to an installed
// console shortcut. A valid new game command needs no panel-side mapping for
// console users. This must never establish authority to delegate a command.
func ConsoleEffects(spec, action map[string]any) ([]string, bool) {
	mapping := ClassifyNamedCommand(spec, action)
	_, lines, ok := commandShape(spec, action, mapping.Transport)
	if !ok {
		return nil, false
	}
	var effects []string
	for _, raw := range lines {
		line, _ := raw.(string)
		if strings.TrimSpace(line) == "" || strings.ContainsRune(line, 0) {
			return nil, false
		}
		if !mapping.Supported {
			effects = append(effects, ConsoleLineEffects(line)...)
		}
	}
	if mapping.Supported && mapping.Effect != "" {
		effects = append(effects, mapping.Effect)
	}
	return effects, true
}

// ConsoleLineEffects follows known effects through game-specific argument
// layouts, prefixes and sequences. An unknown verb remains native input.
func ConsoleLineEffects(line string) []string {
	var effects []string
	for _, statement := range commandStatements(line) {
		fields := strings.Fields(statement)
		if len(fields) == 0 {
			continue
		}
		verb := strings.ToLower(strings.TrimLeft(fields[0], "/#!"))
		verb = verb[strings.LastIndexAny(verb, ".:")+1:]
		effect := canonicalCommandEffect(verb)
		if effect == "" {
			// Some modules separate the same words with hyphens or
			// underscores. Use the same joined form as reservedModuleVerb.
			verb = strings.ReplaceAll(strings.ReplaceAll(verb, "-", ""), "_", "")
			effect = canonicalCommandEffect(verb)
		}
		switch effect {
		case "power.restart or power.stop":
			effects = append(effects, "power.restart", "power.stop")
		case "":
			effects = append(effects, consoleVerbEffects(verb, fields[1:])...)
		default:
			effects = append(effects, effect)
		}
	}
	return effects
}

func consoleVerbEffects(verb string, args []string) []string {
	switch verb {
	case "cancelshutdown":
		return []string{"power.restart"}
	case "svshutdown":
		return []string{"power.restart", "power.stop"}
	case "banip":
		return []string{"players.ban"}
	case "pardonip":
		return []string{"players.unban"}
	}
	query := privateQuery(verb)
	switch query {
	case "":
		return nil
	case "allowlist.view":
		if len(args) > 0 {
			switch strings.ToLower(args[0]) {
			case "add":
				return []string{"allowlist.add"}
			case "remove":
				return []string{"allowlist.remove"}
			}
		}
	case "players.bans":
		return []string{query, "players.banDetails", "players.identityDetails"}
	}
	return []string{query, "players.identityDetails"}
}

// Keep the delegation classifier and the Block check on the same vocabulary.
func privateQuery(verb string) string {
	switch verb {
	case "list", "listplayers", "players", "roster", "playerlist", "getplayerlist", "users", "listpids", "listplayersids", "showplayers":
		return "players.roster"
	case "listbans", "banlist", "bans":
		return "players.bans"
	case "listadmins", "admins":
		return "players.operators"
	case "allowlist", "whitelist":
		return "allowlist.view"
	}
	return ""
}
