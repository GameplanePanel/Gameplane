package serveraccess

// RCONAliases returns the runtime console password variable and every
// configuration key that can supply it. Like the operator's configEnvName,
// the implicit name is the exact, case-sensitive schema key.
func RCONAliases(spec map[string]any) (string, map[string]bool, bool) {
	rcon, ok := contentObject(spec, "rcon")
	if !ok {
		return "", nil, false
	}
	env, ok := rcon["passwordEnv"].(string)
	if !ok && rcon["passwordEnv"] != nil {
		return "", nil, false
	}
	if env == "" {
		return "", nil, true
	}
	fields, ok := contentRows(spec, "configSchema")
	if !ok {
		return "", nil, false
	}
	keys, seen := map[string]bool{}, map[string]bool{}
	for _, raw := range fields {
		row, _ := raw.(map[string]any)
		key, _ := row["name"].(string)
		if key == "" || seen[key] {
			return "", nil, false
		}
		seen[key] = true
		if row["target"] == "file" {
			continue
		}
		name, valid := row["envName"].(string)
		if !valid && row["envName"] != nil {
			return "", nil, false
		}
		if name == "" {
			name = key
		}
		if name == env {
			keys[key] = true
		}
	}
	return env, keys, true
}
