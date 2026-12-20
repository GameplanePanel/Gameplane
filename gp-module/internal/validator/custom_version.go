package validator

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/GameplanePanel/gameplane/gameversion"
	"github.com/GameplanePanel/gameplane/gp-module/internal/common"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// customVersionYAML is GameTemplate.spec.customVersion (spec 050).
type customVersionYAML struct {
	Pattern    string `yaml:"pattern"`
	VersionEnv string `yaml:"versionEnv"`
	Loaders    []struct {
		Loader      string `yaml:"loader"`
		DisplayName string `yaml:"displayName"`
	} `yaml:"loaders"`
	Images         []customVersionImageYAML `yaml:"images"`
	SnapshotImages []customVersionImageYAML `yaml:"snapshotImages"`
}

type customVersionImageYAML struct {
	Below string `yaml:"below"`
	Image string `yaml:"image"`
}

// validateCustomVersion checks the template's custom version rule (spec 050)
// with the shared gameversion rules the operator and API apply: the pattern
// compiles, is anchored and uses only syntax the dashboard reads the same
// way; loaders are named and unique; image bounds parse and increase and
// the last range of each list is open. It also requires every image to be
// pinned by digest, and warns about a loader that neither a catalog entry
// nor capabilities.mods.loaders knows.
func validateCustomVersion(node *yaml.Node) []Finding {
	cvNode := common.FindNode(node, "spec.customVersion")
	if cvNode == nil {
		return nil
	}
	finding := func(level Severity, rule, field, msg, fix string, at *yaml.Node) Finding {
		return Finding{
			Level: level, RuleID: rule, File: "template.yaml",
			Line: at.Line, Column: at.Column, Field: field,
			Message: msg, Remediation: fix,
		}
	}
	var cv customVersionYAML
	if err := cvNode.Decode(&cv); err != nil {
		return []Finding{finding(SeverityError, RuleCustomVersionInvalid, "spec.customVersion",
			fmt.Sprintf("spec.customVersion does not decode: %v", err),
			"Write spec.customVersion as in docs/module-authoring.md (pattern, versionEnv, loaders, images).", cvNode)}
	}
	rule := gameversion.Rule{Pattern: cv.Pattern, VersionEnv: cv.VersionEnv}
	for _, l := range cv.Loaders {
		rule.Loaders = append(rule.Loaders, gameversion.Loader{Name: l.Loader, DisplayName: l.DisplayName})
	}
	for _, im := range cv.Images {
		rule.Images = append(rule.Images, gameversion.ImageRange(im))
	}
	for _, im := range cv.SnapshotImages {
		rule.SnapshotImages = append(rule.SnapshotImages, gameversion.ImageRange(im))
	}
	var findings []Finding
	if err := gameversion.CheckRule(rule); err != nil {
		findings = append(findings, finding(SeverityError, RuleCustomVersionInvalid, "spec.customVersion", err.Error(),
			"Fix the rule: an anchored pattern (^...$) without inline flags, named groups or escapes other than \\d \\w \\s \\b and escaped punctuation; unique loaders; increasing image bounds with an open last entry.", cvNode))
	}
	var template struct {
		Spec map[string]any `yaml:"spec"`
	}
	if cv.VersionEnv != "" && (node.Decode(&template) != nil || !sa.VersionEnvironmentAllowed(template.Spec, cv.VersionEnv)) {
		findings = append(findings, finding(SeverityError, RuleCustomVersionInvalid, "spec.customVersion.versionEnv",
			"The version variable conflicts with a protected or unavailable template input.",
			"Choose a separate variable for the version, outside password, console and mod settings.", cvNode))
	}
	images := append(append([]customVersionImageYAML{}, cv.Images...), cv.SnapshotImages...)
	for _, im := range images {
		if im.Image != "" && !sha256DigestRegex.MatchString(im.Image) {
			findings = append(findings, finding(SeverityError, RuleImageUnpinned, "spec.customVersion", fmt.Sprintf("custom version image %q is not pinned with @sha256 digest", im.Image),
				"Pin every customVersion image by digest, like spec.versions images.", cvNode))
		}
	}
	known := map[string]bool{}
	if loaders := common.FindNode(node, "spec.capabilities.mods.loaders"); loaders != nil && loaders.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(loaders.Content); i += 2 {
			known[loaders.Content[i].Value] = true
		}
	}
	if versions := common.FindNode(node, "spec.versions"); versions != nil && versions.Kind == yaml.SequenceNode {
		for _, v := range versions.Content {
			if l := common.FindNode(v, "loader"); l != nil {
				known[l.Value] = true
			}
		}
	}
	for _, l := range cv.Loaders {
		if l.Loader != "" && !known[l.Loader] {
			findings = append(findings, finding(SeverityWarn, RuleCustomVersionLoaderUnknown, "spec.customVersion.loaders",
				fmt.Sprintf("custom version loader %q is used by no spec.versions entry and has no capabilities.mods.loaders entry", l.Loader),
				"Check the loader name: it selects the mods volume like spec.versions[].loader.", cvNode))
		}
	}
	return findings
}
