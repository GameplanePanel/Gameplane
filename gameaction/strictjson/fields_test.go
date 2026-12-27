package strictjson

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUniqueFields(t *testing.T) {
	for _, tc := range []struct {
		raw             string
		allowNull, want bool
	}{
		{`[{"id":"one"},{"id":"two"}]`, false, true},
		{`{"list":[null]}`, true, true},
		{`{"list":[null]}`, false, false},
		{`{"list":[{"id":"one","ID":"two"}]}`, true, false},
		{`{"key":1,"\u212Aey":2}`, false, false},
		{`{"x":1,"\u0078":2}`, false, false},
		{`{"key":`, false, false},
		{`{1:2}`, false, false},
		{`[1`, false, false},
	} {
		dec := json.NewDecoder(strings.NewReader(tc.raw))
		if got := UniqueFields(dec, tc.allowNull); got != tc.want {
			t.Errorf("UniqueFields(%q, %t) = %t, want %t", tc.raw, tc.allowNull, got, tc.want)
		}
	}
}
