package access

import (
	"reflect"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestOperatorListFollowsTheModuleDeclaration(t *testing.T) {
	declared := map[string]any{"players": map[string]any{"operators": map[string]any{"file": "admins.json"}}}
	for _, tc := range []struct {
		name string
		spec map[string]any
		want bool
	}{
		{"declared", map[string]any{"game": "survival-game", "capabilities": declared}, true},
		{"minecraft java without a declaration", map[string]any{"game": "minecraft-java"}, true},
		{"nothing declared", map[string]any{"game": "survival-game"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got := Server{templateSpec: tc.spec}.gameGate(Request{Action: "players.operators", Operation: sa.Operation{}})
			if got != tc.want {
				t.Fatalf("operator list offered = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestDisplayModsKeepsPackLoadersWithoutTheirEnvironment(t *testing.T) {
	view := displayMods(map[string]any{"registry": map[string]any{"providers": []any{
		map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "PACK", "loaders": []any{"fabric", "forge"}}},
		map[string]any{"provider": "thunderstore", "modpacks": map[string]any{}},
	}}})
	registry, _ := view["registry"].(map[string]any)
	rows, _ := registry["providers"].([]any)
	var packs []any
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		packs = append(packs, row["modpacks"])
	}
	want := []any{
		map[string]any{"mode": "env", "loaders": []string{"fabric", "forge"}},
		map[string]any{"mode": "deps"},
	}
	if !reflect.DeepEqual(packs, want) {
		t.Fatalf("pack view = %#v, want %#v", packs, want)
	}
}
