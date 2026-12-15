package serveraccess

import "strings"

// ContentConfigRule describes an explicit config field that writes to
// an environment variable owned by the template's content controls.
type ContentConfigRule struct {
	Alias      ContentAlias
	fallback   string
	appendMods bool
}

// Control is a derived panel hint. No environment names or template-supplied
// hints are exposed as part of the decision.
func (r ContentConfigRule) Control() string {
	switch r.Alias {
	case 0:
		return ""
	case PackAlias:
		return "modpack"
	case IDAlias:
		return "mods"
	default:
		if r.appendMods {
			return "appendMods"
		}
		return "protected"
	}
}

// Credential marks a schema entry that can supply the provider's key.
func (r ContentConfigRule) Credential() bool { return r.Alias.Credential() }

// DisplayDefault distinguishes a value safe to display in a placement form
// from an implicit default that may contain private registry references.
func (r ContentConfigRule) DisplayDefault(value any) bool {
	s, ok := value.(string)
	return r.Alias == 0 || ok && r.appendMods && plainLaunchArguments(s)
}

// Allows accepts the template's own defaults and unambiguous launch arguments
// for the supported append format. The caller checks removal of any legacy
// overrides independently against the applicable content permissions.
func (r ContentConfigRule) Allows(value any) bool {
	if r.Alias == 0 || value == nil {
		return true
	}
	s, ok := value.(string)
	return ok && (s == "" || !r.Credential() && (s == r.fallback || r.appendMods && plainLaunchArguments(s)))
}

// Plain arguments cannot use quoting, escaping, environment expansion,
// encoding or control characters to construct a second set of mod IDs.
func plainLaunchArguments(s string) bool {
	var compact strings.Builder
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			compact.WriteRune(c)
		case c >= 'A' && c <= 'Z':
			compact.WriteRune(c + 'a' - 'A')
		case strings.ContainsRune(" ._:-?=+,/", c):
			// Ignore punctuation and spaces when checking for a disguised flag.
		default:
			return false
		}
	}
	return !strings.Contains(compact.String(), "mods")
}

// ModConfigurationAliases maps config keys to actual runtime env names,
// following the operator's target and envName handling. File-only settings
// cannot replace environment variables. Missing entries have no restriction.
func ModConfigurationAliases(spec map[string]any) (map[string]ContentConfigRule, bool) {
	aliases, ok := ModEnvironmentAliases(spec)
	if !ok || len(aliases) == 0 {
		return nil, ok
	}
	fields, ok := contentRows(spec, "configSchema")
	if !ok {
		return nil, false
	}
	caps, _ := contentObject(spec, "capabilities")
	mods, _ := contentObject(caps, "mods")
	ids, _ := contentObject(mods, "idList")
	rules := map[string]ContentConfigRule{}
	seen := map[string]bool{}
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		key, _ := field["name"].(string)
		if key == "" || seen[key] {
			return nil, false
		}
		seen[key] = true
		if field["target"] == "file" {
			continue
		}
		env, valid := field["envName"].(string)
		if !valid && field["envName"] != nil {
			return nil, false
		}
		if env == "" {
			env = key
		}
		alias := aliases[env]
		if alias == 0 {
			continue
		}
		fallback, valid := field["default"].(string)
		if !valid && field["default"] != nil {
			return nil, false
		}
		rules[key] = ContentConfigRule{
			Alias: alias, fallback: fallback,
			appendMods: alias == IDAlias|appendAlias && ids["format"] == " -mods={{ids}}",
		}
	}
	return rules, true
}
