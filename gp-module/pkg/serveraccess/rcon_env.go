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
	bindings, ok := schemaBindings(spec)
	if !ok {
		return "", nil, false
	}
	keys := map[string]bool{}
	for key, binding := range bindings {
		if binding.env == env {
			keys[key] = true
		}
	}
	return env, keys, true
}
