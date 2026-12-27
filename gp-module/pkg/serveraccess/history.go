package serveraccess

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// HistoryAnnotation binds permission history to the same optimistic update as
// the GameServer's effective template. Pages are immutable and server-owned.
const HistoryAnnotation = "gameplane.local/access-definition-history"

// DefinitionHistory tracks the current definition of each ID and the pages
// recording previous departures. Only a semantic change adds to the history.
type DefinitionHistory struct {
	Active map[string]string `json:"active,omitempty"`
	Pages  map[string]string `json:"pages,omitempty"`
}

// ReadHistory decodes the operator's effective history, including pre-cutover servers.
func ReadHistory(raw string) (DefinitionHistory, error) {
	var h DefinitionHistory
	if raw == "" {
		return h, nil
	}
	if !canonicalHistory(raw, &h) || len(h.Active)+len(h.Pages) == 0 {
		return DefinitionHistory{}, fmt.Errorf("invalid server access history")
	}
	for id, key := range h.Active {
		if id == "" || !isHexKey(key, sha256.Size) {
			return DefinitionHistory{}, fmt.Errorf("invalid active definition")
		}
	}
	for shard, name := range h.Pages {
		if !isHexKey(shard, 1) || !strings.HasPrefix(name, "gpa-") || !isHexKey(name[4:], 24) {
			return DefinitionHistory{}, fmt.Errorf("invalid departure page reference")
		}
	}
	return h, nil
}

// The controller writes these private records with json.Marshal. Reject
// duplicated IDs, unknown fields and nulls instead of dropping old evidence.
func canonicalHistory(raw string, record any) bool {
	if json.Unmarshal([]byte(raw), record) != nil {
		return false
	}
	encoded, err := json.Marshal(record)
	return err == nil && string(encoded) == raw
}

func isHexKey(key string, size int) bool {
	if len(key) != 2*size {
		return false
	}
	b, err := hex.DecodeString(key)
	return err == nil && hex.EncodeToString(b) == key
}

// ReadHistoryPage checks the requested shard as well as the server-bound
// content hash. An unrelated but otherwise valid page cannot prove absence.
func ReadHistoryPage(uid, name, raw, shard string) (map[string]string, error) {
	var entries map[string]string
	if uid == "" || !isHexKey(shard, 1) || name != HistoryPageName(uid, raw) ||
		!canonicalHistory(raw, &entries) || len(entries) == 0 {
		return nil, fmt.Errorf("invalid server access history page")
	}
	for key, marker := range entries {
		if !isHexKey(key, sha256.Size) || !strings.HasPrefix(key, shard) || strings.TrimSpace(marker) == "" {
			return nil, fmt.Errorf("invalid server access history entry")
		}
	}
	return entries, nil
}

// DefinitionKey identifies one meaning on this installation independently of
// its display name or a later reuse of the same permission ID.
func DefinitionKey(templateUID, id, definition string) string {
	sum := sha256.Sum256([]byte(templateUID + "\x00" + id + "\x00" + definition))
	return hex.EncodeToString(sum[:])
}

// HistoryPageName authenticates an immutable page against its recorded head
// and prevents cross-server reuse of the page.
func HistoryPageName(uid, data string) string {
	sum := sha256.Sum256([]byte(uid + "\x00" + data))
	return "gpa-" + hex.EncodeToString(sum[:24])
}
