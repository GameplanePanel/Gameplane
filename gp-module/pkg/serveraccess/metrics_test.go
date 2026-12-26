package serveraccess

import (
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
