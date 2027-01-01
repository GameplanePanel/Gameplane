package validator

import (
	"errors"
	"fmt"

	"github.com/GameplanePanel/gameplane/gp-module/internal/common"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

// validateChangelog checks the module's release notes (spec 059) with the
// shared modulenotes rules the operator and the API apply. A missing file or a
// missing note for the current version is a warning; a file the panel could not
// read is an error, because it would hold every update until someone confirms.
func validateChangelog(files map[string][]byte) []Finding {
	version := moduleVersion(files["module.yaml"])
	data, ok := files[modulenotes.FileName]
	if !ok {
		if version == "" {
			return nil
		}
		return []Finding{noteMissing(version)}
	}

	log, err := modulenotes.Parse(data, version)
	if err != nil {
		f := changelogInvalid(0, err.Error())
		var problem *modulenotes.Error
		if errors.As(err, &problem) {
			f.Line, f.Message = problem.Line, problem.Msg
		}
		return []Finding{f}
	}
	var findings []Finding
	if log.OutOfOrder > 0 {
		findings = append(findings, changelogInvalid(log.OutOfOrder, "releases must be listed newest first"))
	}
	if version != "" && !log.Has(version) {
		findings = append(findings, noteMissing(version))
	}
	return findings
}

// moduleVersion returns the version of a module.yaml, or "" when it has no
// valid one, which the metadata rules report.
func moduleVersion(moduleYAML []byte) string {
	node, err := common.ParseYAMLNode(moduleYAML)
	if err != nil {
		return ""
	}
	v := common.FindNode(node, "version")
	if v == nil || !modulenotes.ValidVersion(v.Value) {
		return ""
	}
	return v.Value
}

func noteMissing(version string) Finding {
	return Finding{
		Level:       SeverityWarn,
		RuleID:      RuleReleaseNoteMissing,
		File:        modulenotes.FileName,
		Field:       "releases",
		Message:     fmt.Sprintf("version %s has no release note", version),
		Remediation: "Add an entry for this version to changelog.yaml, so people see what changes before they update.",
	}
}

func changelogInvalid(line int, message string) Finding {
	return Finding{
		Level:       SeverityError,
		RuleID:      RuleChangelogInvalid,
		File:        modulenotes.FileName,
		Line:        line,
		Message:     message,
		Remediation: "Correct changelog.yaml as described under Release notes in docs/module-authoring.md.",
	}
}
