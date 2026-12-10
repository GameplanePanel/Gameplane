//go:build e2e

package e2e

import (
	"testing"
)

// TestGameServer_MinecraftJavaCustomVersionBot_Joined boots the trimmed
// vanilla Minecraft server of TestGameServer_MinecraftJavaBot_Joined, but on
// a typed custom version (spec 050) instead of the template's own env: the
// template carries a customVersion rule shaped like the minecraft-java
// module's, and the GameServer selects {version: 1.21.4, loader: vanilla}.
// The operator must resolve the image from the rule's ranges and set TYPE
// (the loader's env) and VERSION (the rule's versionEnv) so that a real
// client completes a login (JOINED). It is opt-in like the other bot tests
// and sits in bot-heavy (research R8).
func TestGameServer_MinecraftJavaCustomVersionBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "minecraft-java")

	spec := minecraftBotSpec()
	spec.Template = "e2e-minecraft-custom"
	spec.DisplayName = "E2E Minecraft custom version"
	// The template image cannot run 1.21.4 (Java 8): the server only boots
	// when the operator takes the image from the rule's range (java21).
	spec.Image = "itzg/minecraft-server:java8"
	// TYPE and VERSION come from the custom entry, not the template env.
	delete(spec.Env, "TYPE")
	delete(spec.Env, "VERSION")
	spec.Env["PAUSE_WHEN_EMPTY_SECONDS"] = "-1"
	spec.CustomVersion = map[string]any{
		"displayName": "Custom version",
		"placeholder": "1.7.10",
		"pattern":     `^1\.[0-9]{1,2}(\.[0-9]{1,2})?$`,
		"versionEnv":  "VERSION",
		"loaders": []any{
			map[string]any{
				"loader": "vanilla", "displayName": "Vanilla",
				"env": []any{map[string]any{"name": "TYPE", "value": "VANILLA"}},
			},
			map[string]any{
				"loader": "forge", "displayName": "Forge",
				"env": []any{map[string]any{"name": "TYPE", "value": "FORGE"}},
			},
		},
		"images": []any{
			map[string]any{"below": "1.17", "image": "itzg/minecraft-server:java8"},
			map[string]any{"image": "itzg/minecraft-server:java21"},
		},
	}
	spec.ServerCustomVersion = map[string]any{"version": "1.21.4", "loader": "vanilla"}
	runGameBotTest(t, spec)
}
