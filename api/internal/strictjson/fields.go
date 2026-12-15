// Package strictjson checks ambiguities accepted by encoding/json.
package strictjson

import (
	"encoding/json"
	"strings"
	"unicode"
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
	token, err := dec.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			name = strings.Map(foldedJSONRune, name)
			if err != nil || !ok || seen[name] || !UniqueFields(dec) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for dec.More() {
			if !UniqueFields(dec) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
}
