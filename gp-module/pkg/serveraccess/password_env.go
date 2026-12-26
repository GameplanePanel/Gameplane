package serveraccess

import "maps"

type schemaBinding struct {
	env      string
	password bool
}

// schemaBindings follows configEnvName in the operator. A file setting
// supplies no environment variable. The implicit variable name preserves case.
func schemaBindings(spec map[string]any) (map[string]schemaBinding, bool) {
	fields, valid := contentRows(spec, "configSchema")
	if !valid {
		return nil, false
	}
	bindings := make(map[string]schemaBinding, len(fields))
	for _, raw := range fields {
		row, _ := raw.(map[string]any)
		key, _ := row["name"].(string)
		if _, duplicate := bindings[key]; key == "" || duplicate {
			return nil, false
		}
		kind, ok := row["type"].(string)
		if !ok && row["type"] != nil {
			return nil, false
		}
		binding := schemaBinding{password: kind == "password"}
		switch row["target"] {
		case "file":
		case nil, "", "env":
			name, ok := row["envName"].(string)
			if !ok && row["envName"] != nil {
				return nil, false
			}
			if name == "" {
				name = key
			}
			binding.env = name
		default:
			return nil, false
		}
		bindings[key] = binding
	}
	return bindings, true
}

// PasswordAliases identifies every password field and every other field
// writing to the same variable. Including aliases in both directions keeps
// projection independent of the declaration order.
func PasswordAliases(spec map[string]any) (env, keys map[string]bool, valid bool) {
	bindings, ok := schemaBindings(spec)
	if !ok {
		return nil, nil, false
	}
	env, keys = map[string]bool{}, map[string]bool{}
	for key, binding := range bindings {
		if binding.password {
			keys[key] = true
			if binding.env != "" {
				env[binding.env] = true
			}
		}
	}
	for key, binding := range bindings {
		if env[binding.env] {
			keys[key] = true
		}
	}
	return env, keys, true
}

// VersionEnvironmentAllowed keeps the user-supplied version out of
// credential, registry and mod-ID variables. Trusted loader defaults
// such as TYPE can still be replaced by the selected pack.
func VersionEnvironmentAllowed(spec map[string]any, name string) bool {
	if name == "" {
		return false
	}
	protected, _, valid := TemplatePasswords(spec)
	aliases, ok := ModEnvironmentAliases(spec)
	return valid && ok && !protected[name] && aliases[name] == 0
}

// TemplatePasswords returns the combined environment and schema aliases for
// typed passwords, console passwords and modpack provider credentials.
func TemplatePasswords(spec map[string]any) (env, keys map[string]bool, valid bool) {
	env, keys, valid = PasswordAliases(spec)
	if !valid {
		return nil, nil, false
	}
	rcon, consoleKeys, consoleValid := RCONAliases(spec)
	rules, schemaValid := ModConfigurationAliases(spec)
	aliases, envValid := ModEnvironmentAliases(spec)
	if !consoleValid || !schemaValid || !envValid {
		return nil, nil, false
	}
	if rcon != "" {
		env[rcon] = true
	}
	maps.Copy(keys, consoleKeys)
	for name, alias := range aliases {
		if alias.Credential() {
			env[name] = true
		}
	}
	for key, rule := range rules {
		if rule.Credential() {
			keys[key] = true
		}
	}
	return env, keys, true
}
