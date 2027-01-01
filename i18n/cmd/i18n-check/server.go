package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/i18n/pack"
)

// isRegistryID reports whether id belongs to the registry the API exports:
// API errors (server.*) and notification text (notify.*).
func isRegistryID(id string) bool {
	return strings.HasPrefix(id, "server.") || strings.HasPrefix(id, "notify.")
}

// syncServer replaces the reference's server.* and notify.* entries with the
// registry and writes the reference back.
func syncServer(path string, ref, registry map[string]pack.Entry) error {
	for id := range ref {
		if isRegistryID(id) {
			delete(ref, id)
		}
	}
	maps.Copy(ref, registry)
	data, err := pack.Marshal(ref)
	if err != nil {
		return err
	}
	if err := writeInDir(filepath.Dir(path), filepath.Base(path), data); err != nil {
		return fmt.Errorf("write reference: %w", err)
	}
	return nil
}

// checkServer reports server.* and notify.* ids that exist on only one side, or
// whose message or description differs between the reference and the registry.
func checkServer(ref, registry map[string]pack.Entry, file string) []pack.Finding {
	ids := map[string]struct{}{}
	for id := range ref {
		if isRegistryID(id) {
			ids[id] = struct{}{}
		}
	}
	for id := range registry {
		ids[id] = struct{}{}
	}
	var out []pack.Finding
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		r, inRef := ref[id]
		g, inReg := registry[id]
		switch {
		case !inRef:
			out = append(out, errFinding(pack.CodeServerDrift, file, id, "registry defines this server.* or notify.* message but the reference does not; run --sync-server"))
		case !inReg:
			out = append(out, errFinding(pack.CodeServerDrift, file, id, "reference has this server.* or notify.* message but the registry does not; run --sync-server"))
		case r.DefaultMessage != g.DefaultMessage || r.Description != g.Description:
			out = append(out, errFinding(pack.CodeServerDrift, file, id, "reference differs from the registry; run --sync-server"))
		}
	}
	return out
}

// isCodeID reports whether an id is extracted from source code. Server,
// condition and notification messages come from registries, not code.
func isCodeID(id string) bool {
	for _, p := range []string{"server.", "condition.", "notify."} {
		if strings.HasPrefix(id, p) {
			return false
		}
	}
	return true
}

// checkExtracted compares the reference with the formatjs extraction for the
// ids that come from code.
func checkExtracted(ref map[string]pack.Entry, data []byte, file string) []pack.Finding {
	ext, err := pack.ParseEntries(data)
	if err != nil {
		return []pack.Finding{errFinding(pack.CodeExtractDrift, file, pack.IDReference, "extracted messages do not parse: "+err.Error())}
	}
	ids := map[string]struct{}{}
	for id := range ref {
		if isCodeID(id) {
			ids[id] = struct{}{}
		}
	}
	for id := range ext {
		if isCodeID(id) {
			ids[id] = struct{}{}
		}
	}
	var out []pack.Finding
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		r, inRef := ref[id]
		e, inExt := ext[id]
		switch {
		case !inExt:
			out = append(out, errFinding(pack.CodeExtractDrift, file, id, "reference has this message but the code no longer extracts it"))
		case !inRef:
			out = append(out, errFinding(pack.CodeExtractDrift, file, id, "the code extracts this message but the reference does not have it"))
		case r.DefaultMessage != e.DefaultMessage || r.Description != e.Description:
			out = append(out, errFinding(pack.CodeExtractDrift, file, id, "reference text differs from the message extracted from the code"))
		}
	}
	return out
}

// checkUsed reports reference ids that no code uses.
func checkUsed(ref map[string]pack.Entry, used map[string]struct{}, file string) []pack.Finding {
	var out []pack.Finding
	for _, id := range slices.Sorted(maps.Keys(ref)) {
		if _, ok := used[id]; !ok {
			out = append(out, errFinding(pack.CodeUnusedID, file, id, "not used by any code; delete it from the reference"))
		}
	}
	return out
}

// registryItem is one entry of the --registry JSON array.
type registryItem struct {
	ID          string `json:"id"`
	English     string `json:"english"`
	Description string `json:"description"`
}

func loadRegistry(path string) (map[string]pack.Entry, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
	}
	var items []registryItem
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("parse registry %s: %w", path, err)
	}
	out := make(map[string]pack.Entry, len(items))
	for _, it := range items {
		out[it.ID] = pack.Entry{DefaultMessage: it.English, Description: it.Description}
	}
	return out, nil
}

// readIDs reads one message id per line, ignoring blank lines.
func readIDs(path string) (map[string]struct{}, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read used ids: %w", err)
	}
	set := map[string]struct{}{}
	for _, line := range strings.Split(string(data), "\n") {
		if id := strings.TrimSpace(line); id != "" {
			set[id] = struct{}{}
		}
	}
	return set, nil
}
