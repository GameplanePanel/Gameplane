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

// UniqueFields consumes one value, rejecting repeated object keys at any
// depth. Callers choose whether null is valid and check for trailing data.
func UniqueFields(dec *json.Decoder, allowNull bool) bool {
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
			if err != nil || !ok || seen[name] || !UniqueFields(dec, allowNull) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for dec.More() {
			if !UniqueFields(dec, allowNull) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
}
