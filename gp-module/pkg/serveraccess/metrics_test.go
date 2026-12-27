package serveraccess

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestStatusDefinitionPreservesOfficialReadoutsAndRejectsCommandsWithOtherEffects(t *testing.T) {
	for _, tc := range []struct {
		game, protocol string
		m              StatusMetric
	}{
		{"minecraft-java", "source", StatusMetric{ID: "seed", DisplayName: "World seed", Command: "seed", Regex: `Seed: \[(?P<value>-?\d+)\]`}},
		{"minecraft-java", "source", StatusMetric{ID: "difficulty", DisplayName: "Difficulty", Command: "difficulty", Regex: `The difficulty is (?P<value>\w+)`}},
		{"minecraft-java", "source", StatusMetric{ID: "online", DisplayName: "Online players", Command: "list", Regex: `There are (?P<value>\d+) of a max`}},
		{"palworld", "palworld", StatusMetric{ID: "server-fps", DisplayName: "Server frame rate", Command: "metrics", Regex: `"serverfps"\s*:\s*(?P<value>[0-9]+)\s*[,}]`, Unit: "FPS",
			Performance: &PerformanceMetric{Signal: "frame_rate", Unit: "per_second"}}},
	} {
		if def := tc.m.Definition(tc.game, tc.protocol); def == "" || def == tc.m.Definition(tc.game+"-other", tc.protocol) || def == tc.m.Definition(tc.game, "none") {
			t.Fatalf("readout missing or not bound to game and protocol: %s", tc.m.ID)
		}
	}
	base := StatusMetric{ID: "difficulty", Command: "difficulty", Regex: "(?P<value>[0-9]+)"}
	for _, cmd := range []string{"", "   ", "stats; #kick Alex", "/kick {{.Params.player}} {{.Params.reason}}", "BANID 0 user", "save-all flush", "mp_pause_match", "say hello", "stats\n!quit", strings.Repeat("x", MaxStatusCommandBytes+1)} {
		m := base
		m.Command = cmd
		if m.Definition("minecraft-java", "source") != "" {
			t.Errorf("issued a metric binding for %q", cmd)
		}
	}
	for _, pattern := range []string{"", "[", "(.)", "(?P<value>.*)(?P<value>.*)", strings.Repeat("x", MaxStatusRegexBytes) + "(?P<value>.)"} {
		m := base
		m.Regex = pattern
		if m.Definition("minecraft-java", "source") != "" {
			t.Errorf("issued a metric binding for invalid extraction %q", pattern)
		}
	}
}

func TestStatusQueryRejectsKnownWritesAndProtectedPlayerData(t *testing.T) {
	for _, tc := range []struct {
		game, protocol string
		commands       []string
	}{
		{"minecraft-java", "source", []string{
			"difficulty hard", "/Difficulty {{.Params.level}}", "seed; minecraft:difficulty hard", "difficulty\n/minecraft:ban Alex",
			"gamerule keepInventory true", "weather rain", "time set noon", "give Alex apple", "gamemode creative", "save-on", "save-off",
			"list", "list uuids", "list\x00suffix", "whitelist list", "allowlist add Alex", "banlist players", "op Alex",
		}},
		{"palworld", "palworld", []string{"SAVE", "announce hello", "info\rSave", "metrics && announce message", "players", "settings", " SETTINGS extra"}},
		{"vintage-story", "source", []string{"stats", "status | stats", "list clients", "autosavenow"}},
		{"ark-survival-evolved", "source", []string{"ListPlayers", "serverchat hello", "SaveWorld", "admincheat SaveWorld", "cheat KickPlayer Alex", "admincheat /ListPlayers"}},
		{"conan-exiles", "source", []string{"broadcast hello", "listplayers", "listbans"}},
		{"factorio", "source", []string{"/players online", "/save", "/server-save", "/mute Alex"}},
		{"rust", "websocket", []string{"playerlist", "server.save", "env.time 12"}},
		{"dayz", "battleye", []string{"players", "#lock", "#unlock"}},
		{"nuclear-option", "nuclearoption", []string{"get-player-list", "kick-player id", "banlist-add id", "banlist-remove id", "send-chat-message text", "set-next-mission 1", "set-time-remaining 60.0"}},
		{"satisfactory", "satisfactory", []string{"server.SaveGame world", "SaveGame"}},
		{"minecraft-proxy", "source", []string{"end"}},
		{"dont-starve-together", "cli", []string{"c_save()", "c_shutdown(true)", "c_rollback(1)"}},
		{"terraria", "cli", []string{"noon", "settle", "exit"}},
		{"unturned", "cli", []string{"Day", "Night"}},
		{"squad", "source", []string{"AdminChangeLayer map"}},
		{"cs2", "source", []string{"status; mp_restartgame 5", "changelevel dust", "exec file", "bot_add", "mp_swapteams"}},
		{"project-zomboid", "source", []string{"save", "servermsg message", "startrain", "reloadoptions"}},
	} {
		for _, command := range tc.commands {
			m := StatusMetric{ID: "test", Command: command, Regex: "(?P<value>.*)"}
			if m.ValidateQuery(tc.game, tc.protocol) == nil || m.Definition(tc.game, tc.protocol) != "" {
				t.Errorf("%s accepted protected command %q", tc.game, command)
			}
		}
	}
	for _, q := range []string{"stats", "status", "difficulty", "gamerule keepInventory", "time query daytime", "weather", "custom-query /players", "settings"} {
		m := StatusMetric{ID: "test", Command: q, Regex: "(?P<value>.*)"}
		if m.Definition("custom-game", "rest") == "" {
			t.Errorf("unrelated custom query rejected: %q", q)
		}
	}
}

func TestStatusPlayerCountExtractionIsExactAndAdapterBound(t *testing.T) {
	m := StatusMetric{ID: "online", Command: "list", Regex: `There are (?P<value>\d+) of a max`}
	if !m.RequiresPlayerCount("minecraft-java", "source") || m.Definition("minecraft-java", "source") == "" {
		t.Fatal("reviewed Minecraft online count unavailable or unguarded")
	}
	if m.Definition("minecraft-java", "rest") != "" || m.Definition("other", "source") != "" {
		t.Fatal("anonymous count extraction accepted on another game or protocol")
	}
	for _, cmd := range []string{"LIST", "/list", "minecraft:list", "list uuids", "list; seed", "seed\nlist", " list "} {
		other := m
		other.Command = cmd
		if other.Definition("minecraft-java", "source") != "" {
			t.Errorf("count exception accepted altered command %q", cmd)
		}
	}
	m.Regex += "|(?P<name>.*)"
	if m.Definition("minecraft-java", "source") != "" {
		t.Fatal("count exception accepted changed extraction")
	}
	m = StatusMetric{ID: "server-fps", Command: "metrics", Regex: `"serverfps"\s*:\s*(?P<value>[0-9]+)\s*[,}]`}
	if m.RequiresPlayerCount("palworld", "palworld") || m.Definition("palworld", "palworld") == "" {
		t.Fatal("the shipped Palworld FPS extraction must remain independent")
	}
	m.Regex = `"currentplayernum":(?P<value>\d+)`
	for _, cmd := range []string{"metrics", " MeTrIcS extra "} {
		m.Command = cmd
		if !m.RequiresPlayerCount("third-party", "palworld") || m.RequiresPlayerCount("third-party", "rest") || m.Definition("third-party", "palworld") == "" {
			t.Errorf("Palworld adapter behavior lost for %q", cmd)
		}
	}
}

func TestCountPrerequisiteChangesOnlyTheAffectedMetricBindings(t *testing.T) {
	// Recreate the previously reviewed wire shapes. Ordinary queries must
	// keep their approvals when a sibling begins requiring players.count.
	legacy := func(fields any) string {
		t.Helper()
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(b)
		return hex.EncodeToString(digest[:])
	}
	rcon := map[string]any{"protocol": "source"}
	rows := []any{
		map[string]any{"id": "online", "command": "list", "regex": `There are (?P<value>\d+) of a max`},
		map[string]any{"id": "difficulty", "command": "difficulty", "regex": `The difficulty is (?P<value>\w+)`},
	}
	spec := map[string]any{
		"game": "minecraft-java", "rcon": rcon,
		"capabilities": map[string]any{"status": map[string]any{"metrics": rows}},
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "online", "action": "metrics.view", "selector": map[string]any{"field": "online"}},
			map[string]any{"id": "difficulty", "action": "metrics.view", "selector": map[string]any{"field": "difficulty"}},
		}},
	}
	c, err := TemplateCandidate("verified", spec, "image", "/data")
	if err != nil || len(c.Permissions) != 2 {
		t.Fatalf("metric review: %#v %v", c, err)
	}
	for i, p := range c.Permissions {
		count := p.ID == "online"
		required := []string{"server.view"}
		if count {
			required = append(required, "players.count")
		}
		if got, _ := p.Meaning["requires"].([]string); !slices.Equal(got, required) {
			t.Fatalf("%s review requires %v, want %v", p.ID, got, required)
		}
		row := rows[i].(map[string]any)
		m := StatusMetric{ID: p.ID, Command: row["command"].(string), Regex: row["regex"].(string)}
		oldProof := legacy(struct {
			Game, Protocol string
			Metric         StatusMetric
		}{"minecraft-java", "source", m})
		oldDirect := "sha256:" + legacy(map[string]any{"game": "minecraft-java", "rcon": rcon, "image": "image", "dataRoot": "/data", "mapping": row})
		oldReview := "sha256:" + legacy(map[string]any{"action": "metrics.view", "selector": p.Selector, "requires": []string{"server.view"}, "check": "effective-module-metric", "viewField": "", "game": "minecraft-java", "rcon": rcon, "image": "image", "dataRoot": "/data", "implementation": row})
		direct, err := BundledDefinition(spec, "image", "/data", "metrics.view", p.Selector)
		proof := m.Definition("minecraft-java", "source")
		if err != nil || proof == "" || direct == "" || p.Definition == "" || (proof != oldProof) != count || (direct != oldDirect) != count || (p.Definition != oldReview) != count {
			t.Fatalf("%s changed the wrong binding: proof=%v direct=%v review=%v err=%v", p.ID, proof != oldProof, direct != oldDirect, p.Definition != oldReview, err)
		}
	}
}

func TestStatusQueryExplainsProtectedProjection(t *testing.T) {
	for _, tc := range []struct{ game, protocol, query, guidance string }{
		{"vintage-story", "source", "STATS", "reviewed player count action"},
		{"palworld", "palworld", " SETTINGS extra", "authorized settings projection"},
	} {
		metric := StatusMetric{Command: tc.query}
		err := metric.ValidateQuery(tc.game, tc.protocol)
		if err == nil || !strings.Contains(err.Error(), tc.guidance) {
			t.Errorf("%s: want guidance on %s, got %v", tc.game, tc.guidance, err)
		}
	}
}
