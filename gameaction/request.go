package gameaction

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/gameaction/strictjson"
)

// Request is the shared action envelope. The API supplies the authoritative
// Definition for RCON, regardless of any value received from the client.
type Request struct {
	ID         string            `json:"id"`
	Definition string            `json:"definition,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
}

// DecodeScopedRequest accepts one bounded JSON request. Check the original
// tokens because encoding/json silently merges duplicate keys and decodes
// null parameter values as empty strings, bypassing declared defaults.
func DecodeScopedRequest(raw []byte) (Request, bool) {
	var req Request
	if !utf8.Valid(raw) || !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(raw)), false) || json.Unmarshal(raw, &req) != nil {
		return Request{}, false
	}
	return req, true
}
