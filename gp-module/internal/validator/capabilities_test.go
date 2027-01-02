package validator

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func capabilityFindings(t *testing.T, capabilities string) []Finding {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("spec:\n  capabilities: "+capabilities+"\n"), &doc); err != nil {
		t.Fatal(err)
	}
	return append(validateQuiesceReplies(&doc), validateModpackLoaders(&doc)...)
}

func TestCapabilityDeclarations(t *testing.T) {
	const commands = `quiesce: [off, save], unquiesce: [on]`
	for _, tc := range []struct {
		name, capabilities string
		level              Severity // "" means no finding
		message            string
	}{
		{"nothing declared", `{}`, "", ""},
		{"all replies", `{quiesce: {` + commands + `, replies: [{command: off, pattern: "Off"}, {command: save, pattern: "Saved"}, {command: on, pattern: "On|Already on"}]}}`, "", ""},
		{"no replies", `{quiesce: {` + commands + `}}`, SeverityWarn, "declares no replies"},
		{"missing reply", `{quiesce: {` + commands + `, replies: [{command: off, pattern: "Off"}, {command: save, pattern: "Saved"}]}}`, SeverityError, `no reply declared for "on"`},
		{"repeated reply", `{quiesce: {` + commands + `, replies: [{command: off, pattern: "Off"}, {command: off, pattern: "Saved"}]}}`, SeverityError, "more than one reply"},
		{"invalid pattern", `{quiesce: {` + commands + `, replies: [{command: off, pattern: "("}]}}`, SeverityError, "invalid reply pattern"},
		{"accepts silence", `{quiesce: {` + commands + `, replies: [{command: off, pattern: ".*"}]}}`, SeverityError, "accepts an empty reply"},
		{"malformed", `{quiesce: {quiesce: {a: b}}}`, SeverityError, "invalid quiesce declaration"},
		{"known pack loader", `{mods: {loaders: {bepinex: {path: p}}, registry: {providers: [{provider: thunderstore, modpacks: {loaders: [bepinex]}}]}}}`, "", ""},
		{"unknown pack loader", `{mods: {loaders: {bepinex: {path: p}}, registry: {providers: [{provider: thunderstore, modpacks: {loaders: [fabric]}}]}}}`, SeverityError, `name the loader "fabric"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings := capabilityFindings(t, tc.capabilities)
			if tc.level == "" {
				if len(findings) != 0 {
					t.Fatalf("unexpected findings: %+v", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].Level != tc.level || !strings.Contains(findings[0].Message, tc.message) {
				t.Fatalf("findings = %+v, want one %s with %q", findings, tc.level, tc.message)
			}
		})
	}
}
