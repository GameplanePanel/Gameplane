package validator

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/GameplanePanel/gameplane/gp-module/internal/common"
)

// envNameRegex mirrors the GameTemplate CRD pattern for configSchema envName.
var envNameRegex = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var allowedConfigTypes = map[string]bool{
	"string":   true,
	"int":      true,
	"bool":     true,
	"enum":     true,
	"password": true,
}

var credentialKeywords = []string{
	"PASSWORD",
	"TOKEN",
	"SECRET",
	"KEY",
	"AUTH",
}

func validateConfigSchemaRules(node *yaml.Node) []Finding {
	var findings []Finding
	cfgNode := common.FindNode(node, "spec.configSchema")
	if cfgNode == nil || cfgNode.Kind != yaml.SequenceNode {
		return nil
	}

	var envFields []envFieldRef
	for i, item := range cfgNode.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}

		nameNode := common.FindNode(item, "name")
		typeNode := common.FindNode(item, "type")

		fieldName := ""
		nameLine := item.Line
		if nameNode != nil {
			fieldName = nameNode.Value
			nameLine = nameNode.Line
		}

		fieldType := ""
		typeLine := item.Line
		if typeNode != nil {
			fieldType = typeNode.Value
			typeLine = typeNode.Line
		}

		if fieldType != "" && !allowedConfigTypes[fieldType] {
			col := 0
			if typeNode != nil {
				col = typeNode.Column
			}
			findings = append(findings, Finding{
				Level:       SeverityError,
				RuleID:      RuleInvalidConfigType,
				File:        "template.yaml",
				Line:        typeLine,
				Column:      col,
				Field:       fmt.Sprintf("spec.configSchema[%d].type", i),
				Message:     fmt.Sprintf("configSchema type %q is invalid (allowed: string, int, bool, enum, password)", fieldType),
				Remediation: "Change field type to one of the supported Gameplane types.",
			})
		}

		defaultNode := common.FindNode(item, "default")
		defaultVal := ""
		if defaultNode != nil {
			defaultVal = defaultNode.Value
		}

		// Type-specific default and enum validation
		switch fieldType {
		case "int":
			if defaultNode != nil && defaultVal != "" {
				if _, err := strconv.Atoi(defaultVal); err != nil {
					findings = append(findings, Finding{
						Level:       SeverityError,
						RuleID:      RuleInvalidConfigType,
						File:        "template.yaml",
						Line:        defaultNode.Line,
						Column:      defaultNode.Column,
						Field:       fmt.Sprintf("spec.configSchema[%d].default", i),
						Message:     fmt.Sprintf("configSchema field %q default value %q is not a valid integer", fieldName, defaultVal),
						Remediation: "Provide a valid integer default value.",
					})
				}
			}
		case "bool":
			if defaultNode != nil && defaultVal != "" {
				lower := strings.ToLower(defaultVal)
				if lower != "true" && lower != "false" {
					findings = append(findings, Finding{
						Level:       SeverityError,
						RuleID:      RuleInvalidConfigType,
						File:        "template.yaml",
						Line:        defaultNode.Line,
						Column:      defaultNode.Column,
						Field:       fmt.Sprintf("spec.configSchema[%d].default", i),
						Message:     fmt.Sprintf("configSchema field %q default value %q is not a valid boolean (true/false)", fieldName, defaultVal),
						Remediation: "Provide 'true' or 'false' as the boolean default value.",
					})
				}
			}
		case "enum":
			optsNode := common.FindNode(item, "enum")
			if optsNode == nil || optsNode.Kind != yaml.SequenceNode || len(optsNode.Content) == 0 {
				col := item.Column
				if optsNode != nil {
					col = optsNode.Column
				}
				findings = append(findings, Finding{
					Level:       SeverityError,
					RuleID:      RuleInvalidConfigType,
					File:        "template.yaml",
					Line:        item.Line,
					Column:      col,
					Field:       fmt.Sprintf("spec.configSchema[%d].enum", i),
					Message:     fmt.Sprintf("configSchema enum field %q must specify a non-empty enum list", fieldName),
					Remediation: "Provide an 'enum' array with at least one allowed value.",
				})
			} else if defaultNode != nil && defaultVal != "" {
				found := false
				for _, opt := range optsNode.Content {
					if opt.Value == defaultVal {
						found = true
						break
					}
				}
				if !found {
					findings = append(findings, Finding{
						Level:       SeverityError,
						RuleID:      RuleInvalidConfigType,
						File:        "template.yaml",
						Line:        defaultNode.Line,
						Column:      defaultNode.Column,
						Field:       fmt.Sprintf("spec.configSchema[%d].default", i),
						Message:     fmt.Sprintf("configSchema enum field %q default %q is not in enum list", fieldName, defaultVal),
						Remediation: "Set default to one of the declared enum values.",
					})
				}
			}
		}

		// Credential name check
		upper := strings.ToUpper(fieldName)
		isCred := false
		// Split field name on '_' and '-' to match whole tokens only
		tokens := strings.FieldsFunc(upper, func(r rune) bool {
			return r == '_' || r == '-'
		})
		for _, token := range tokens {
			for _, kw := range credentialKeywords {
				if token == kw {
					isCred = true
					break
				}
			}
			if isCred {
				break
			}
		}

		if isCred && fieldType != "password" && fieldType != "" {
			col := 0
			if nameNode != nil {
				col = nameNode.Column
			}
			findings = append(findings, Finding{
				Level:       SeverityError,
				RuleID:      RuleInsecureAuthField,
				File:        "template.yaml",
				Line:        nameLine,
				Column:      col,
				Field:       fmt.Sprintf("spec.configSchema[%d].name", i),
				Message:     fmt.Sprintf("field %q appears to be a credential but has type %q instead of \"password\"", fieldName, fieldType),
				Remediation: "Set 'type: password' so the operator stores value securely in a Secret instead of plaintext CR.",
			})
		}

		// autoFromMemoryLimit percent check
		memNode := common.FindNode(item, "autoFromMemoryLimit")
		if memNode != nil {
			pctNode := common.FindNode(memNode, "percent")
			if pctNode == nil {
				findings = append(findings, Finding{
					Level:       SeverityError,
					RuleID:      RuleInvalidMemoryPercent,
					File:        "template.yaml",
					Line:        memNode.Line,
					Column:      memNode.Column,
					Field:       fmt.Sprintf("spec.configSchema[%d].autoFromMemoryLimit.percent", i),
					Message:     fmt.Sprintf("autoFromMemoryLimit for field %q requires 'percent' property", fieldName),
					Remediation: "Specify 'percent: <1-100>' inside autoFromMemoryLimit.",
				})
			} else {
				pctVal, err := strconv.Atoi(pctNode.Value)
				if err != nil || pctVal < 1 || pctVal > 100 {
					findings = append(findings, Finding{
						Level:       SeverityError,
						RuleID:      RuleInvalidMemoryPercent,
						File:        "template.yaml",
						Line:        pctNode.Line,
						Column:      pctNode.Column,
						Field:       fmt.Sprintf("spec.configSchema[%d].autoFromMemoryLimit.percent", i),
						Message:     fmt.Sprintf("autoFromMemoryLimit percent %q must be an integer between 1 and 100", pctNode.Value),
						Remediation: "Set percent between 1 and 100 (e.g. 75 for 75%).",
					})
				}
			}
		}

		envFinding, ref := checkConfigEnvName(item, i, fieldName)
		if envFinding != nil {
			findings = append(findings, *envFinding)
		}
		if ref != nil {
			envFields = append(envFields, *ref)
		}
	}

	return append(findings, envNameCollisions(envFields)...)
}

// envFieldRef is one env-target configSchema field and the env var it
// exports, for the collision check.
type envFieldRef struct {
	index   int
	name    string
	env     string
	renamed bool
	line    int
	column  int
}

// checkConfigEnvName validates a field's optional envName the way the
// operator does: a valid env var name, and only on target env fields.
// It returns the field's env export for the collision check, or nil for
// file-target fields.
func checkConfigEnvName(item *yaml.Node, i int, fieldName string) (*Finding, *envFieldRef) {
	target := "env"
	if t := common.FindNode(item, "target"); t != nil && t.Value != "" {
		target = t.Value
	}
	envNode := common.FindNode(item, "envName")
	ref := &envFieldRef{index: i, name: fieldName, env: fieldName, line: item.Line, column: item.Column}
	if target == "file" {
		ref = nil
	}
	if envNode == nil || envNode.Value == "" {
		return nil, ref
	}
	field := fmt.Sprintf("spec.configSchema[%d].envName", i)
	if target == "file" {
		return &Finding{
			Level:       SeverityError,
			RuleID:      RuleTemplateSchemaViolation,
			File:        "template.yaml",
			Line:        envNode.Line,
			Column:      envNode.Column,
			Field:       field,
			Message:     fmt.Sprintf("envName on field %q has no effect because its target is file", fieldName),
			Remediation: "Remove envName, or set 'target: env'.",
		}, nil
	}
	if !envNameRegex.MatchString(envNode.Value) {
		return &Finding{
			Level:       SeverityError,
			RuleID:      RuleTemplateSchemaViolation,
			File:        "template.yaml",
			Line:        envNode.Line,
			Column:      envNode.Column,
			Field:       field,
			Message:     fmt.Sprintf("envName %q on field %q is not a valid env var name", envNode.Value, fieldName),
			Remediation: "Use letters, digits and underscores, not starting with a digit.",
		}, ref
	}
	ref.env = envNode.Value
	ref.renamed = true
	ref.line = envNode.Line
	ref.column = envNode.Column
	return nil, ref
}

// envNameCollisions reports two env-target fields exporting the same env
// var when either one sets envName, which the operator refuses at
// reconcile time. Plain duplicate names are left to other checks.
func envNameCollisions(refs []envFieldRef) []Finding {
	var findings []Finding
	owner := make(map[string]envFieldRef, len(refs))
	renamed := make(map[string]bool)
	for _, r := range refs {
		if r.renamed {
			renamed[r.env] = true
		}
		if prev, ok := owner[r.env]; ok && renamed[r.env] {
			findings = append(findings, Finding{
				Level:       SeverityError,
				RuleID:      RuleTemplateSchemaViolation,
				File:        "template.yaml",
				Line:        r.line,
				Column:      r.column,
				Field:       fmt.Sprintf("spec.configSchema[%d].envName", r.index),
				Message:     fmt.Sprintf("config fields %q and %q both export env var %q", prev.name, r.name, r.env),
				Remediation: "Give each env field a distinct envName (or name).",
			})
			continue
		}
		owner[r.env] = r
	}
	return findings
}
