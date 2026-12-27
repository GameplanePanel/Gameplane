package validator

import (
	"fmt"
	"regexp"

	"gopkg.in/yaml.v3"

	"github.com/GameplanePanel/gameplane/gp-module/internal/common"
)

// validateQuiesceReplies checks what the agent checks before it pauses a game
// for a backup: every command needs a pattern that recognizes its reply.
// Without one, the agent ignores the whole declaration.
func validateQuiesceReplies(doc *yaml.Node) []Finding {
	node := common.FindNode(doc, "spec.capabilities.quiesce")
	if node == nil {
		return nil
	}
	finding := func(level Severity, message, remediation string) []Finding {
		return []Finding{{
			Level: level, RuleID: RuleTemplateSchemaViolation, File: "template.yaml",
			Field: "spec.capabilities.quiesce.replies", Line: node.Line, Column: node.Column,
			Message: message, Remediation: remediation,
		}}
	}
	var spec struct {
		Quiesce   []string `yaml:"quiesce"`
		Unquiesce []string `yaml:"unquiesce"`
		Replies   []struct {
			Command string `yaml:"command"`
			Pattern string `yaml:"pattern"`
		} `yaml:"replies"`
	}
	if err := node.Decode(&spec); err != nil {
		return finding(SeverityError, fmt.Sprintf("invalid quiesce declaration: %v", err),
			"Declare quiesce and unquiesce as command lists and replies as command and pattern pairs.")
	}
	if len(spec.Replies) == 0 {
		return finding(SeverityWarn, "quiesce declares no replies, so backups may not pause this game and copy its files live",
			"Add a replies entry with the expected reply of each quiesce and unquiesce command.")
	}
	known := map[string]bool{}
	for _, reply := range spec.Replies {
		re, err := regexp.Compile(reply.Pattern)
		if err != nil {
			return finding(SeverityError, fmt.Sprintf("invalid reply pattern for %q: %v", reply.Command, err),
				"Use Go regular expression syntax.")
		}
		if re, err = regexp.Compile(`\A(?:` + reply.Pattern + `)\z`); err != nil || re.MatchString("") {
			return finding(SeverityError, fmt.Sprintf("the reply pattern for %q accepts an empty reply", reply.Command),
				"Write a pattern that matches only the text the game prints when the command worked.")
		}
		if known[reply.Command] {
			return finding(SeverityError, fmt.Sprintf("more than one reply pattern for %q", reply.Command),
				"Join the accepted replies in one pattern with |.")
		}
		known[reply.Command] = true
	}
	for _, cmd := range append(append([]string{}, spec.Quiesce...), spec.Unquiesce...) {
		if !known[cmd] {
			return finding(SeverityError, fmt.Sprintf("no reply declared for %q, so backups would not pause this game", cmd),
				"Add a replies entry for every quiesce and unquiesce command.")
		}
	}
	return nil
}

// validateModpackLoaders rejects a loader that no mod directory belongs to:
// the Modpacks tab could never match it.
func validateModpackLoaders(doc *yaml.Node) []Finding {
	node := common.FindNode(doc, "spec.capabilities.mods")
	if node == nil {
		return nil
	}
	var mods struct {
		Loaders  map[string]yaml.Node `yaml:"loaders"`
		Registry struct {
			Providers []struct {
				Provider string `yaml:"provider"`
				Modpacks struct {
					Loaders []string `yaml:"loaders"`
				} `yaml:"modpacks"`
			} `yaml:"providers"`
		} `yaml:"registry"`
	}
	if err := node.Decode(&mods); err != nil {
		return nil // The CRD reports a malformed block with its exact path.
	}
	var findings []Finding
	for i, provider := range mods.Registry.Providers {
		for _, loader := range provider.Modpacks.Loaders {
			if _, ok := mods.Loaders[loader]; ok {
				continue
			}
			findings = append(findings, Finding{
				Level: SeverityError, RuleID: RuleTemplateSchemaViolation, File: "template.yaml",
				Field: fmt.Sprintf("spec.capabilities.mods.registry.providers[%d].modpacks.loaders", i),
				Line:  node.Line, Column: node.Column,
				Message:     fmt.Sprintf("%s modpacks name the loader %q, which capabilities.mods.loaders does not declare", provider.Provider, loader),
				Remediation: "Use a key of capabilities.mods.loaders.",
			})
		}
	}
	return findings
}
