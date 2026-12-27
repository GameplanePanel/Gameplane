// Package strictjson checks ambiguities accepted by encoding/json.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	shared "github.com/GameplanePanel/gameplane/gameaction/strictjson"
)

// UniqueFields consumes a single value. Reject repeated object keys anywhere
// inside the value. The caller checks for trailing data when decoding a body.
func UniqueFields(dec *json.Decoder) bool {
	return shared.UniqueFields(dec, true)
}

// Decode accepts one value with unique keys and no unknown struct fields.
// A null value may have a documented meaning, such as clearing a setting.
func Decode(raw []byte, dst any) bool {
	return decode(raw, dst, true)
}

// DecodeNonNullBody also rejects null anywhere in the supplied document.
// encoding/json otherwise silently treats a null scalar as an omitted value.
func DecodeNonNullBody(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	return err == nil && utf8.Valid(raw) && decode(raw, dst, false)
}

func decode(raw []byte, dst any, allowNull bool) bool {
	if !shared.UniqueFields(json.NewDecoder(bytes.NewReader(raw)), allowNull) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && errors.Is(dec.Decode(new(any)), io.EOF)
}
