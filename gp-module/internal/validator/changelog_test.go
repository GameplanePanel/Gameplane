package validator

import (
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/modulenotes"
)

func TestValidateChangelog(t *testing.T) {
	header := "apiVersion: " + modulenotes.APIVersion + "\nreleases:\n"
	cases := []struct {
		name      string
		module    string
		changelog string // "" means no file
		rule      string // "" means no finding
		level     Severity
		line      int
		message   string
	}{
		{name: "note for the current version", module: "version: 1.1.0\n", changelog: header + "  - {version: 1.1.0, notes: a}\n  - {version: 1.0.0, notes: b}\n"},
		{name: "no file", module: "version: 1.1.0\n", rule: RuleReleaseNoteMissing, level: SeverityWarn, message: "version 1.1.0"},
		{name: "no note for the current version", module: "version: 1.1.0\n", changelog: header + "  - {version: 1.0.0, notes: b}\n", rule: RuleReleaseNoteMissing, level: SeverityWarn, message: "version 1.1.0"},
		{name: "damaged", module: "version: 1.1.0\n", changelog: header + "  - {version: 1.1.0, note: a}\n", rule: RuleChangelogInvalid, level: SeverityError, line: 3, message: `unknown key "note"`},
		{name: "empty file", module: "version: 1.1.0\n", changelog: "\n", rule: RuleChangelogInvalid, level: SeverityError, message: "empty"},
		{name: "not newest first", module: "version: 1.1.0\n", changelog: header + "  - {version: 1.0.0, notes: b}\n  - {version: 1.1.0, notes: a}\n", rule: RuleChangelogInvalid, level: SeverityError, line: 4, message: "newest first"},
		{name: "note above the module", module: "version: 1.1.0\n", changelog: header + "  - {version: 1.2.0, notes: a}\n", rule: RuleChangelogInvalid, level: SeverityError, line: 3, message: "newer than the module"},
		// The metadata rules report a bad version; the notes must not add to it.
		{name: "module without a valid version, no file", module: "version: latest\n"},
		{name: "module that does not parse, good file", module: "a: [\n", changelog: header + "  - {version: 1.0.0, notes: b}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string][]byte{"module.yaml": []byte(tc.module)}
			if tc.changelog != "" {
				files[modulenotes.FileName] = []byte(tc.changelog)
			}
			got := validateChangelog(files)
			if tc.rule == "" {
				if len(got) != 0 {
					t.Fatalf("findings = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("findings = %+v, want one", got)
			}
			f := got[0]
			if f.RuleID != tc.rule || f.Level != tc.level || f.Line != tc.line || f.File != modulenotes.FileName || !strings.Contains(f.Message, tc.message) {
				t.Errorf("finding = %+v", f)
			}
		})
	}
}
