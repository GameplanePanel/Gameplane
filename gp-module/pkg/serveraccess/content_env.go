package serveraccess

// ContentAlias identifies the declared selections that own an environment
// variable. More than one provider can share a name.
type ContentAlias uint8

// PackAlias and IDAlias mark variables supplied by the active modpack and
// the server's ID list, respectively. Shared names carry both bits.
const (
	PackAlias ContentAlias = 1 << iota
	IDAlias
	appendAlias
	credentialAlias
)

// Credential identifies every use of a variable that may carry a provider
// credential, even if another provider uses the same name for ordinary data.
func (a ContentAlias) Credential() bool { return a&credentialAlias != 0 }

func contentObject(row map[string]any, key string) (map[string]any, bool) {
	if row[key] == nil {
		return nil, true
	}
	m, ok := row[key].(map[string]any)
	return m, ok
}

func contentRows(row map[string]any, key string) ([]any, bool) {
	if row[key] == nil {
		return nil, true
	}
	values, ok := row[key].([]any)
	return values, ok
}

// ModEnvironmentAliases inspects the effective GameTemplate spec. The caller
// supplies the spec itself, without the containing resource. Only the explicit
// per-server inputs are subject to these rules. Template and version defaults
// (such as a loader's TYPE) still come from the admitted template.
func ModEnvironmentAliases(spec map[string]any) (map[string]ContentAlias, bool) {
	caps, capsOK := contentObject(spec, "capabilities")
	mods, modsOK := contentObject(caps, "mods")
	ids, idsOK := contentObject(mods, "idList")
	registry, regOK := contentObject(mods, "registry")
	providers, rowsOK := contentRows(registry, "providers")
	if !capsOK || !modsOK || !idsOK || !regOK || !rowsOK {
		return nil, false
	}
	aliases := map[string]ContentAlias{}
	if ids != nil {
		name, _ := ids["env"].(string)
		if name == "" {
			return nil, false
		}
		aliases[name] = IDAlias
		switch ids["mode"] {
		case nil, "", "replace":
		case "append":
			aliases[name] |= appendAlias
		default:
			return nil, false
		}
	}
	for _, raw := range providers {
		provider, ok := raw.(map[string]any)
		pack, valid := contentObject(provider, "modpacks")
		if !ok || !valid || !addPackAliases(aliases, pack) {
			return nil, false
		}
	}
	return aliases, true
}

func addPackAliases(aliases map[string]ContentAlias, pack map[string]any) bool {
	for _, key := range []string{"refEnv", "versionEnv", "apiKeyEnv"} {
		name, ok := pack[key].(string)
		if !ok && pack[key] != nil {
			return false
		}
		if name != "" {
			aliases[name] |= PackAlias
			if key == "apiKeyEnv" {
				aliases[name] |= credentialAlias
			}
		}
	}
	env, ok := contentRows(pack, "env")
	if !ok {
		return false
	}
	for _, raw := range env {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" {
			return false
		}
		aliases[name] |= PackAlias
	}
	return true
}

// FilterCopiedContentEnv removes every explicit raw override regenerated from
// an authorized pack or ID list. Refuse unmigrated aliases and launch argument
// overrides in append mode, which may also contain unrelated user settings.
// The returned slice preserves the original order and does not modify inputs.
func FilterCopiedContentEnv(env []any, aliases map[string]ContentAlias, hasPack, hasIDs bool) ([]any, bool) {
	var covered ContentAlias
	if hasPack {
		covered |= PackAlias | credentialAlias
	}
	if hasIDs {
		covered |= IDAlias
	}
	out := make([]any, 0, len(env))
	for _, raw := range env {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		kind := aliases[name]
		if name == "" || kind&^covered != 0 {
			return nil, false
		}
		if kind == 0 {
			out = append(out, raw)
		}
	}
	return out, true
}
