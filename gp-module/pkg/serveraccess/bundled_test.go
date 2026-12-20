package serveraccess

import (
	"encoding/json"
	"os"
	"testing"
)

// Release fixtures record the inputs actually consumed by the reviewed
// mappings from GameplanePanel/module@d33222bbe3b3e5683686ccb68eb4f04077597f3c.
// Other commands, keys and metrics must never be selected by these seeds.
const palworldMapping = `{
	"game":"palworld",
	"image":"thijsvanloef/palworld-server-docker:latest@sha256:4145c58737fcd9f9f03d35de6bf33c0008b829b65d3080822bc46830bdb38fdf",
	"storage":{"mountPath":"/palworld"},
	"env":[{"name":"REST_API_ENABLED","value":"true"},{"name":"REST_API_PORT","value":"8212"},{"name":"PORT","value":"8211"},{"name":"QUERY_PORT","value":"27015"},{"name":"UPDATE_ON_BOOT","value":"true"}],
	"rcon":{"passwordEnv":"ADMIN_PASSWORD","port":8212,"protocol":"palworld"},
	"capabilities":{"status":{"metrics":[{"command":"metrics","id":"server-fps","performance":{"signal":"frame_rate","unit":"per_second"},"regex":"\"serverfps\"\\s*:\\s*(?P<value>[0-9]+)\\s*[,}]","unit":"FPS"}]}}
}`

func TestBundledMappingsMatchReviewedDefinitions(t *testing.T) {
	tf2Mapping, err := os.ReadFile("testdata/tf2.json")
	if err != nil {
		t.Fatal(err)
	}
	roles := BaseRoleSeeds()
	for _, tc := range []struct {
		act, fixture string
		role         Role
	}{
		{"files.write", string(tf2Mapping), roles[2]},
		{"actions.run", string(tf2Mapping), roles[3]},
		{"settings.game.edit", string(tf2Mapping), roles[3]},
		{"settings.environment.view", string(tf2Mapping), roles[3]},
		{"metrics.view", palworldMapping, roles[3]},
	} {
		t.Run(tc.act, func(t *testing.T) {
			var spec map[string]any
			if err := json.Unmarshal([]byte(tc.fixture), &spec); err != nil {
				t.Fatal(err)
			}
			g := selected(t, tc.role, tc.act)
			s := g.Selectors[0]
			image := spec["image"].(string)
			mount := spec["storage"].(map[string]any)["mountPath"].(string)
			def, err := BundledDefinition(spec, image, mount, tc.act, s)
			if err != nil || def != s.Definition {
				t.Fatalf("reviewed %s, got %s (%v)", s.Definition, def, err)
			}
			spec["command"] = []any{"different-entrypoint"}
			s.Definition, err = BundledDefinition(spec, image, mount, tc.act, s)
			if err != nil || g.Covers(s) {
				t.Fatalf("changed command retained old selection: %s %v", s.Definition, err)
			}
			if _, err := BundledDefinition(spec, "", mount, tc.act, s); err == nil {
				t.Fatal("missing runtime image")
			}
		})
	}
}

func TestBundledMappingsRejectAbsentAndAmbiguousDefinitions(t *testing.T) {
	for _, spec := range []map[string]any{
		{},
		{"capabilities": map[string]any{"actions": []any{map[string]any{"id": "a"}, map[string]any{"id": "a"}}}},
	} {
		if _, err := BundledDefinition(spec, "image", "/data", "actions.run", Selector{ActionID: "a"}); err == nil {
			t.Fatal("missing or ambiguous action permitted")
		}
	}
	if _, err := BundledDefinition(nil, "image", "/data", "files.read", Selector{Path: "../outside", Mode: "exact"}); err == nil {
		t.Fatal("bad path")
	}
	if _, err := BundledDefinition(nil, "image", "/data", "power.restart", Selector{}); err == nil {
		t.Fatal("unknown mapping")
	}
}
