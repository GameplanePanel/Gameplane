package serveraccess

import (
	"fmt"
	"strings"
)

// These exact extractions are the Minecraft gateway count and the bundled
// Palworld FPS readout. A similar pattern could capture names or other fields.
const (
	minecraftOnline = `There are (?P<value>\d+) of a max`
	palworldFPS     = `"serverfps"\s*:\s*(?P<value>[0-9]+)\s*[,}]`
)

func (m StatusMetric) minecraftCount(game, protocol string) bool {
	return game == "minecraft-java" && protocol == "source" && m.Command == "list" && m.Regex == minecraftOnline
}

// RequiresPlayerCount applies to the reviewed anonymous list extraction and
// to Palworld's metrics endpoint, which also returns currentplayernum and
// maxplayernum. Only the reviewed FPS extraction is independent of counts.
func (m StatusMetric) RequiresPlayerCount(game, protocol string) bool {
	if m.minecraftCount(game, protocol) {
		return true
	}
	if protocol != "palworld" || m.Command == "metrics" && m.Regex == palworldFPS {
		return false
	}
	// Palworld dispatches on the first space-separated word, ignoring any
	// remaining arguments for GET endpoints.
	verb, _, _ := strings.Cut(strings.TrimSpace(m.Command), " ")
	return strings.ToLower(verb) == "metrics"
}

func metricRequiresPlayerCount(spec map[string]any, implementation any) bool {
	entry, _ := implementation.(map[string]any)
	command, _ := entry["command"].(string)
	regex, _ := entry["regex"].(string)
	game, _ := spec["game"].(string)
	rcon, _ := spec["rcon"].(map[string]any)
	protocol, _ := rcon["protocol"].(string)
	return (StatusMetric{Command: command, Regex: regex}).RequiresPlayerCount(game, protocol)
}

// ValidateQuery rejects known effects before a readout can be reviewed,
// selected or polled. Custom games can still supply their own read-only
// queries. Their authors remain responsible for unfamiliar command syntax.
func (m StatusMetric) ValidateQuery(game, protocol string) error {
	// Source RCON terminates command bodies at the first NUL. A suffix
	// there would make the checked verb differ from the one executed.
	if strings.IndexByte(m.Command, 0) >= 0 {
		return fmt.Errorf("a status command cannot contain NUL")
	}
	if err := ValidateCommandReference(m.Command, false); err != nil {
		return err
	}
	if m.minecraftCount(game, protocol) {
		return nil
	}
	for _, statement := range commandStatements(m.Command) {
		parts := strings.Fields(strings.ToLower(statement))
		if len(parts) == 0 {
			continue
		}
		original := parts[0]
		verb := metricVerb(original)
		if (verb == "cheat" || verb == "admincheat") && len(parts) > 1 {
			parts = parts[1:]
			verb = metricVerb(parts[0])
		}
		if verb != original {
			if err := ValidateCommandReference(verb, false); err != nil {
				return err
			}
		}
		switch verb {
		case "list", "players", "listplayers", "playerlist", "get-player-list", "listbans", "banlist", "whitelist", "allowlist":
			return fmt.Errorf("player lists require an authorized player projection")
		case "stats":
			if game == "vintage-story" {
				return fmt.Errorf("reading Vintage Story stats requires the reviewed player count action")
			}
		case "settings":
			if protocol == "palworld" {
				return fmt.Errorf("reading Palworld settings requires an authorized settings projection")
			}
		}
		if metricMutation(game, verb, parts[1:]) {
			return fmt.Errorf("a status query cannot execute a game action")
		}
	}
	return nil
}

func metricVerb(word string) string {
	return strings.TrimPrefix(strings.TrimLeft(strings.Trim(word, "\"'"), "/#!"), "minecraft:")
}

// Account for the different command spellings used by the supported game
// adapters. Some verbs are also queries when their value argument is absent.
func metricMutation(game, verb string, args []string) bool {
	switch verb {
	case "end":
		return game == "minecraft-proxy"
	case "day", "night":
		return game == "unturned"
	case "dawn", "noon", "dusk", "midnight", "settle":
		return game == "terraria"
	case "difficulty", "env.time", "motd", "weather":
		return len(args) > 0
	case "gamerule":
		return len(args) > 1
	case "time":
		return len(args) > 0 && (args[0] == "set" || args[0] == "add")
	case "give", "gamemode", "op", "deop", "mute",
		"announce", "broadcast", "serverchat", "servermsg", "send-chat-message",
		"save", "save-on", "save-off", "server-save", "autosavenow", "saveworld", "savegame",
		"server.save", "server.savegame", "cancelshutdown", "exit",
		"kick-player", "banlist-add", "banlist-remove", "set-next-mission", "set-time-remaining",
		"lock", "unlock", "adminchangelayer", "settimeofday", "destroywilddinos", "setmessageoftheday", "slomo",
		"mp_restartgame", "changelevel", "exec", "mp_warmup_start", "mp_warmup_end", "mp_swapteams", "bot_add", "bot_kick",
		"reloadoptions", "chopper", "gunshot", "alarm", "startrain", "stoprain", "startstorm":
		return true
	}
	if game == "dont-starve-together" {
		name, _, _ := strings.Cut(verb, "(")
		switch name {
		case "c_announce", "c_save", "c_shutdown", "c_rollback", "c_regenerateworld", "theworld:pushevent":
			return true
		}
	}
	return false
}
