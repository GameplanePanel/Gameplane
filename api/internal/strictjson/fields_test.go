package strictjson

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNonNullBodyKeepsOrdinaryNullableDocumentsIndependent(t *testing.T) {
	type request struct {
		Values []struct {
			Key string `json:"key"`
		} `json:"values"`
	}
	const valid = `{"values":[{"key":"x"}]}`
	for _, tc := range []struct {
		raw               string
		ordinary, nonNull bool
	}{
		{valid, true, true},
		{`{}`, true, true},
		{`null`, true, false},
		{`{"values":null}`, true, false},
		{`{"values":[null]}`, true, false},
		{`{"values":[{"key":null}]}`, true, false},
		{`{"values":[{"key":"x","Key":"y"}]}`, false, false},
		{`{"values":[{"key":"x","\u212aey":"y"}]}`, false, false},
		{`{"values":[{"key":"x","other":true}]}`, false, false},
		{valid + `{}`, false, false},
		{valid + "!", false, false},
	} {
		if got := Decode([]byte(tc.raw), new(request)); got != tc.ordinary {
			t.Errorf("Decode(%s)=%v", tc.raw, got)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/", strings.NewReader(tc.raw))
		if got := DecodeNonNullBody(httptest.NewRecorder(), req, new(request), 1<<10); got != tc.nonNull {
			t.Errorf("DecodeNonNullBody(%s)=%v", tc.raw, got)
		}
	}
}
