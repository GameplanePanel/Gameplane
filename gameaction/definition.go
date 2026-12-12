package gameaction

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// Definition binds the commands and accepted parameters the API reviewed to
// the exact implementation loaded by the agent in the target game pod.
func Definition(commands []string, params []Param) string {
	semantic := slices.Clone(params)
	for i := range semantic {
		semantic[i].DisplayName = ""
		semantic[i].Description = ""
		if len(semantic[i].Enum) == 0 {
			semantic[i].Enum = nil
		}
	}
	if len(semantic) == 0 {
		semantic = nil
	}
	body, err := json.Marshal(struct {
		Commands []string
		Params   []Param
	}{commands, semantic})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}
