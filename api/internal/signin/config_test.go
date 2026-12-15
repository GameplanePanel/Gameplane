package signin

import "testing"

func TestStoredSignInRequiresAnUnambiguousProvider(t *testing.T) {
	const local = `{"name":"local","kind":"local","enabled":false}`
	const external = `{"name":"corp","kind":"oidc","issuer":"https://id.example","clientID":"panel","enabled":true}`
	for _, raw := range []string{
		"", "{", "null", "{}", `{"providers":[null]}`, `{"providers":[{}]}`,
		`{"providers":[{"kind":"unknown","enabled":true}]}`,
		`{"providers":[{"kind":"local","enabled":"false"}]}`,
		`{"providers":[` + local + `,{"kind":"local","enabled":true}]}`,
		`{"providers":[` + external + `,` + external + `]}`,
		`{"providers":[` + local + `],"helmOverride":{"roleRules":"broken"}}`,
		`{"providers":[{"name":"corp","kind":"oidc","issuer":"https://id","enabled":true}]}`,
		`{"providers":[{"name":"corp","kind":"oidc","issuer":" ","clientID":"client"}]}`,
		`{"providers":[{"kind":"local","enabled":false,"Enabled":true}]}`,
		`{"providers":[{"kind":"oidc","\u212Aind":"local","enabled":true}]}`,
		`{"providers":[` + local + `],"providers":[` + external + `]}`,
	} {
		for _, helm := range []bool{false, true} {
			if _, err := Parse(raw, helm); err == nil {
				t.Errorf("accepted %q (Helm=%v)", raw, helm)
			}
		}
	}
	for _, raw := range []string{`{"providers":[]}`, `{"helmOverride":{"defaultRole":"deny"}}`, `{"providers":null,"helmOverride":{"roleRules":[]}}`} {
		if _, err := Parse(raw, false); err == nil {
			t.Errorf("accepted Helm-only row without install: %q", raw)
		}
		if got, err := Parse(raw, true); err != nil || len(got.Providers) > 0 {
			t.Errorf("lost install-time provider or enabled an extra provider: %+v, %v", got, err)
		}
	}
	for _, raw := range []string{`{"providers":[` + external + `]}`, `{"providers":[{"kind":"local","enabled":false}]}`, `{"providers":[` + local + `,` + external + `],"futureSetting":true}`} {
		if got, err := Parse(raw, false); err != nil || len(got.Providers) == 0 {
			t.Errorf("valid provider configuration refused: %v", err)
		}
	}
}
