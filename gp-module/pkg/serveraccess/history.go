package serveraccess

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &h); err != nil {
			return h, err
		}
	}
	return h, nil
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
