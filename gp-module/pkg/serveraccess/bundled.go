package serveraccess

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// Bundled selectors bind to the logical repository and verified signer, not
// the display/installation name. The key fingerprint is SHA-256 of the DER
// SubjectPublicKeyInfo in signing/cosign.pub.
const officialSource = "oci:ghcr.io/gameplanepanel/gameplane-modules/"
const officialSigner = "#spki-sha256:65af02818586c7c72dbd3489e6e2ed5cb2da7e593c537942cb0bd3afec2d9594"

func shippedTF2(s Selector) Selector {
	s.Template = officialSource + "team-fortress-2" + officialSigner
	switch {
	case s.Path != "":
		// In the bundled installation the Source server's data directory is
		// /home/steam/tf-dedicated. LoadSpecificMOTDMsg reads this exact
		// file; ShowURL's disabled-HTML branch passes motd_text to ShowText.
		// https://github.com/ValveSoftware/source-sdk-2013/blob/master/src/game/server/gameinterface.cpp#L1907-L1933
		// https://github.com/ValveSoftware/source-sdk-2013/blob/master/src/game/client/game_controls/vguitextwindow.cpp#L157-L172
		s.Definition = "sha256:bf103cca482be0eb61c1fcf815ce7d3e1b7cac702744dc0734eb77d98fd0b060"
	case s.Field != "":
		s.Definition = "sha256:7c9883920492e2236ea24771513a72d757ae11fcee9176047b2d140a85b8a7ce"
	case s.ActionID != "":
		s.Definition = "sha256:32efcf82b174f64696f79962508790cb4b40658028afe85ae25583afd9733d67"
	}
	return s
}

// ReviewedCommand reports exact mappings published in the shipped catalog.
func ReviewedCommand(s Selector) bool {
	return s.ActionID == "broadcast" && s == shippedTF2(Selector{ActionID: "broadcast"})
}

// ReviewedMetric reports the exact readout published in the shipped catalog.
func ReviewedMetric(s Selector) bool {
	return s == shippedPalworldMetric()
}

func shippedPalworldMetric() Selector {
	return Selector{
		Template:   officialSource + "palworld" + officialSigner,
		Field:      "server-fps",
		Definition: "sha256:589a7d6ca67e728d1163ad67e47ad435a3435891cdb5c77ecb7b98d6b049389c",
	}
}

// BundledDefinition identifies a reviewed backing mapping for the shipped
// game-specific selectors. Callers verify source and publisher independently
// and supply the effective admitted runtime spec, resolved image, and mounted
// data root. An unknown or unverified runtime is unavailable. This digest is
// never accepted as a credential or as approval for another selector.
func BundledDefinition(spec map[string]any, image, dataRoot, action string, s Selector) (string, error) {
	if image == "" || dataRoot == "" {
		return "", fmt.Errorf("unresolved image or data root")
	}
	fields := map[string]any{"image": image, "dataRoot": dataRoot}
	for _, key := range []string{"game", "command", "args", "env", "agent", "configFiles", "rcon", "consoleMode"} {
		if v, exists := spec[key]; exists {
			fields[key] = v
		}
	}
	caps, _ := spec["capabilities"].(map[string]any)
	switch {
	case strings.HasPrefix(action, "files."):
		if !ValidPath(s.Path) || (s.Mode != "exact" && s.Mode != "subtree") {
			return "", fmt.Errorf("invalid file selector")
		}
		fields["path"], fields["mode"] = s.Path, s.Mode
		// A content loader or generated file that moves onto the selected
		// path can change who consumes it and must undergo another review.
		fields["mods"] = caps["mods"]
		fields["storage"] = spec["storage"]
	case action == "actions.run":
		fields["mapping"] = actionEntry(caps["actions"], s.ActionID)
	case action == "metrics.view":
		status, _ := caps["status"].(map[string]any)
		fields["mapping"] = definitionEntry(status["metrics"], "id", s.Field)
		if metricRequiresPlayerCount(spec, fields["mapping"]) {
			fields["requires"] = []string{"players.count"}
		}
	case action == "settings.game.view" || action == "settings.game.edit" ||
		action == "settings.environment.view" || action == "settings.environment.edit":
		fields["mapping"] = definitionEntry(spec["configSchema"], "name", s.Field)
	default:
		return "", fmt.Errorf("no bundled mapping for %q", action)
	}
	if m, present := fields["mapping"]; present && m == nil {
		return "", fmt.Errorf("missing or ambiguous template mapping")
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("encode reviewed mapping: %w", err)
	}
	hash := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(hash[:]), nil
}

func actionEntry(entries any, id string) any {
	cmd, ok := definitionEntry(entries, "id", id).(map[string]any)
	if !ok || !validActionFlags(cmd) {
		return nil
	}
	return cmd
}

func definitionEntry(entries any, key, value string) any {
	rows, _ := entries.([]any)
	var found map[string]any
	for _, row := range rows {
		entry, _ := row.(map[string]any)
		if value == "" || entry[key] != value {
			continue
		}
		if found != nil {
			return nil
		}
		found = maps.Clone(entry)
		for _, label := range []string{"displayName", "description", "icon", "group"} {
			delete(found, label)
		}
	}
	if found == nil {
		return nil
	}
	return found
}
