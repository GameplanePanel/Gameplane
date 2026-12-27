package gameaction

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

func TestDecodeScopedRequest(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want Request
	}{
		{`{"id":"save"}`, Request{ID: "save"}},
		{`{"id":"save","params":{},"consoleShortcut":true}`, Request{ID: "save", Params: map[string]string{}}},
		{`{"id":"kick","definition":"digest","params":{"player":"Alex","reason":""}}`,
			Request{ID: "kick", Definition: "digest", Params: map[string]string{"player": "Alex", "reason": ""}}},
	} {
		got, ok := DecodeScopedRequest([]byte(tc.raw))
		if !ok || got.ID != tc.want.ID || got.Definition != tc.want.Definition ||
			(got.Params == nil) != (tc.want.Params == nil) || !maps.Equal(got.Params, tc.want.Params) {
			t.Errorf("decode %s got %+v, valid=%v", tc.raw, got, ok)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "consoleShortcut") {
			t.Fatalf("forwarded a client-supplied console hint: %s", raw)
		}
	}
}

func TestDecodeScopedRequestRejectsAmbiguity(t *testing.T) {
	for _, raw := range []string{
		``, `null`, `[]`, `{"id":`, `{"id":"save"}{}`, `{"id":"save", 1}`,
		"{\"id\":\"\xff\"}", `{"id":42}`, `{"id":"save","definition":true}`,
		`{"id":"save","ID":"other"}`, `{"id":"save","id":"save"}`,
		`{"id":"save","definition":"old","defini\u0074ion":"new"}`,
		`{"id":"save","params":{},"Params":{}}`,
		`{"id":"kick","params":{"player":"Alex","player":"Sam"}}`,
		`{"id":"kick","params":{"player":"Alex","pl\u0061yer":"Sam"}}`,
		`{"id":"kick","params":{"player":"Alex","PLAYER":"Sam"}}`,
		`{"id":"save","params":{"key":"one","\u212Aey":"two"}}`,
		`{"id":"save","extra":[{"x":1,"x":2}]}`,
		`{"id":null}`, `{"id":"save","definition":null}`, `{"id":"save","params":null}`,
		`{"id":"kick","params":{"reason":null}}`,
		`{"id":"save","params":{"count":1}}`, `{"id":"save","params":{"flag":false}}`,
		`{"id":"save","params":{"name":[]}}`, `{"id":"save","params":{"name":{}}}`,
	} {
		if _, ok := DecodeScopedRequest([]byte(raw)); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}
