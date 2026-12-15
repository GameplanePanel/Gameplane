package serveraccess

import (
	"encoding/json"
	"testing"
)

// Release fixtures record the inputs actually consumed by the reviewed
// mappings from GameplanePanel/module@d33222bbe3b3e5683686ccb68eb4f04077597f3c.
// Other commands, keys and metrics must never be selected by these seeds.
const tf2Mapping = `{
	"game":"team-fortress-2",
	"image":"cm2network/tf2:latest@sha256:39c03ecbee022350a13aec49c7948263c00b5a0d5874b72faf0f4193de863e7b",
	"storage":{"mountPath":"/home/steam/tf-dedicated","size":"15Gi"},
	"env":[{"name":"HOME","value":"/home/steam"}],
	"rcon":{"passwordEnv":"SRCDS_RCONPW","port":27015,"protocol":"source"},
	"consoleMode":"rcon",
	"configSchema":[{"default":"Gameplane TF2 Server","name":"SRCDS_HOSTNAME","type":"string"}],
	"capabilities":{
		"actions":[{"command":"say \"{{.Params.message}}\"","id":"broadcast","params":[{"displayName":"Message","name":"message","required":true,"type":"string"}]}],
		"mods":{"extensions":[".so",".smx"],"install":{"allowedHosts":["github.com",".githubusercontent.com"],"maxSizeMB":256},"path":"tf/addons"}
	}
}`

const palworldMapping = `{
	"game":"palworld",
	"image":"thijsvanloef/palworld-server-docker:latest@sha256:4145c58737fcd9f9f03d35de6bf33c0008b829b65d3080822bc46830bdb38fdf",
	"storage":{"mountPath":"/palworld"},
	"env":[{"name":"REST_API_ENABLED","value":"true"},{"name":"REST_API_PORT","value":"8212"},{"name":"PORT","value":"8211"},{"name":"QUERY_PORT","value":"27015"},{"name":"UPDATE_ON_BOOT","value":"true"}],
	"rcon":{"passwordEnv":"ADMIN_PASSWORD","port":8212,"protocol":"palworld"},
	"capabilities":{"status":{"metrics":[{"command":"metrics","id":"server-fps","performance":{"signal":"frame_rate","unit":"per_second"},"regex":"\"serverfps\"\\s*:\\s*(?P<value>[0-9]+)\\s*[,}]","unit":"FPS"}]}}
}`

func TestBundledMappingsMatchReviewedDefinitions(t *testing.T) {
	roles := BaseRoleSeeds()
	for _, tc := range []struct {
		act, fixture string
		role         Role
	}{
		{"files.write", tf2Mapping, roles[2]},
		{"actions.run", tf2Mapping, roles[3]},
		{"settings.game.edit", tf2Mapping, roles[3]},
		{"settings.environment.view", tf2Mapping, roles[3]},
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
