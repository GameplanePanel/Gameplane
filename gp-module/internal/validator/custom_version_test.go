package validator

import (
	"strings"
	"testing"
)

const cvDigest = "@sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"

// cvValidRule is a minecraft-java style customVersion block (spec 050).
const cvValidRule = `  customVersion:
    placeholder: "1.7.10"
    pattern: '^1\.[0-9]{1,2}(\.[0-9]{1,2})?$'
    versionEnv: VERSION
    loaders:
      - { loader: forge, displayName: Forge, env: [{ name: TYPE, value: FORGE }] }
      - { loader: vanilla, displayName: Vanilla }
    images:
      - { below: "1.17", image: "itzg/minecraft-server:java8` + cvDigest + `" }
      - { image: "itzg/minecraft-server:java21` + cvDigest + `" }
`

// cvFilesFor builds an in-memory module whose template has the given
// customVersion block and one forge catalog entry (so forge is a known loader).
func cvFilesFor(customVersion string) map[string][]byte {
	return map[string][]byte{
		"module.yaml": []byte(`apiVersion: gameplane.local/module/v1
name: cv-test
displayName: CV Test
version: 1.0.0
game: minecraft-java
summary: customVersion validation fixture
`),
		"template.yaml": []byte(`apiVersion: gameplane.io/v1alpha1
kind: GameTemplate
metadata:
  name: cv-test
spec:
  game: minecraft-java
  displayName: CV Test
  version: 1.0.0
  image: "ghcr.io/example/game` + cvDigest + `"
  versions:
    - id: forge-1.20.1
      displayName: 1.20.1 · Forge
      loader: forge
      image: "ghcr.io/example/game` + cvDigest + `"
` + customVersion),
		"README.md": []byte("# CV test\n"),
	}
}

// cvFindingsFor returns the findings whose field is under spec.customVersion.
func cvFindingsFor(t *testing.T, customVersion string) []Finding {
	t.Helper()
	report, err := ValidateFiles("cv-test", cvFilesFor(customVersion), ValidateOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var out []Finding
	for _, f := range report.Findings {
		if strings.HasPrefix(f.Field, "spec.customVersion") {
			out = append(out, f)
		}
	}
	return out
}

func hasRule(findings []Finding, rule string, level Severity) bool {
	for _, f := range findings {
		if f.RuleID == rule && f.Level == level {
			return true
		}
	}
	return false
}

func TestValidate_CustomVersion_Absent(t *testing.T) {
	if got := cvFindingsFor(t, ""); len(got) != 0 {
		t.Errorf("findings without customVersion: %+v", got)
	}
}

func TestValidate_CustomVersion_ValidRule(t *testing.T) {
	got := cvFindingsFor(t, cvValidRule)
	// vanilla is in no catalog entry and no mods loader: a warning only.
	if len(got) != 1 || !hasRule(got, RuleCustomVersionLoaderUnknown, SeverityWarn) || !strings.Contains(got[0].Message, `"vanilla"`) {
		t.Errorf("findings = %+v, want one loader warning for vanilla", got)
	}
}

func TestValidate_CustomVersion_Invalid(t *testing.T) {
	cases := map[string]string{
		"unanchored pattern": strings.Replace(cvValidRule, `'^1\.[0-9]{1,2}(\.[0-9]{1,2})?$'`, `'1\.[0-9]+'`, 1),
		"inline flag":        strings.Replace(cvValidRule, `'^1\.[0-9]{1,2}(\.[0-9]{1,2})?$'`, `'^(?i)a$'`, 1),
		"password alias":     cvValidRule + "  configSchema:\n    - {name: password, type: password, envName: VERSION}\n",
		"mod list alias":     cvValidRule + "  capabilities:\n    mods:\n      idList: {env: VERSION}\n",
		"no version env":     strings.Replace(cvValidRule, "    versionEnv: VERSION\n", "", 1),
		"repeated loader":    strings.Replace(cvValidRule, "loader: vanilla", "loader: forge", 1),
		"bounded last range": strings.Replace(cvValidRule, `{ image: "itzg/minecraft-server:java21`, `{ below: "1.21", image: "itzg/minecraft-server:java21`, 1),
		"does not decode":    "  customVersion:\n    loaders: forge\n",
	}
	for name, block := range cases {
		if got := cvFindingsFor(t, block); !hasRule(got, RuleCustomVersionInvalid, SeverityError) {
			t.Errorf("%s: findings = %+v, want %s error", name, got, RuleCustomVersionInvalid)
		}
	}
}

func TestValidate_CustomVersion_ImageUnpinned(t *testing.T) {
	block := strings.Replace(cvValidRule, `java8`+cvDigest, `java8`, 1)
	got := cvFindingsFor(t, block)
	if !hasRule(got, RuleImageUnpinned, SeverityError) {
		t.Errorf("findings = %+v, want %s error", got, RuleImageUnpinned)
	}
	if hasRule(got, RuleCustomVersionInvalid, SeverityError) {
		t.Errorf("an unpinned image must not make the rule invalid: %+v", got)
	}
}
