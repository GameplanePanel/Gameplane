// Package strictjson checks ambiguities accepted by encoding/json.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Match encoding/json's case-insensitive struct fields, including aliases
// such as K and the Kelvin sign that simple uppercasing leaves distinct.
func foldedJSONRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

// UniqueFields consumes a single value. Reject repeated object keys anywhere
// inside the value. The caller checks for trailing data when decoding a body.
func UniqueFields(dec *json.Decoder) bool {
	return uniqueFields(dec, true)
}

func uniqueFields(dec *json.Decoder, allowNull bool) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	switch token {
	case nil:
		return allowNull
	case json.Delim('{'):
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			name = strings.Map(foldedJSONRune, name)
			if err != nil || !ok || seen[name] || !uniqueFields(dec, allowNull) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for dec.More() {
			if !uniqueFields(dec, allowNull) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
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
	if !uniqueFields(json.NewDecoder(bytes.NewReader(raw)), allowNull) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && errors.Is(dec.Decode(new(any)), io.EOF)
}
