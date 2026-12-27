package handlers

import (
	"fmt"
	"reflect"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

const lastAppliedManifest = "kubectl.kubernetes.io/last-applied-configuration"

// Credentials in a template may be supplied by the base environment, a
// version, a provider's own fixed environment, or a schema default. A slot
// records its original position so a marker can never move a credential.
type templateLiteral struct {
	row      map[string]any
	key      string
	provider bool
}

func (l templateLiteral) mask() {
	if l.key == "enum" {
		l.row[l.key] = []any{configRedactedMarker}
	} else {
		l.row[l.key] = configRedactedMarker
	}
}

type templateInputs struct {
	rules    configRules
	literals map[string]templateLiteral
	links    map[string]string
	envRefs  map[string]bool
	rconKey  string
	env      contentEnvironment
}

func templateRows(obj map[string]any, path ...string) ([]any, bool) {
	raw, found, err := unstructured.NestedFieldNoCopy(obj, path...)
	if err != nil {
		return nil, false
	}
	if !found || raw == nil {
		return nil, true
	}
	rows, ok := raw.([]any)
	return rows, ok
}

func (in templateInputs) readEnv(owner map[string]any, group string) bool {
	rows, ok := templateRows(owner, "env")
	if !ok {
		return false
	}
	for i, raw := range rows {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" {
			return false
		}
		reference, found, err := unstructured.NestedString(row, "valueFrom", "secretKeyRef", "name")
		if err != nil || found && len(validation.IsDNS1123Subdomain(reference)) != 0 {
			return false
		}
		if found {
			in.envRefs[reference] = true
		}
		if !in.rules.secretEnv[name] {
			continue
		}
		id := fmt.Sprintf("%s/%d/%s", group, i, name)
		if value := row["value"]; value != nil && value != "" {
			if _, ok := value.(string); !ok {
				return false
			}
			in.literals[id] = templateLiteral{row, "value", in.env.raw[name].Credential()}
		}
		if found {
			in.links[id] = reference
		}
	}
	return true
}

func templateCredentialInputs(tmpl *unstructured.Unstructured) (templateInputs, bool) {
	in := templateInputs{literals: map[string]templateLiteral{}, links: map[string]string{}, envRefs: map[string]bool{}}
	if tmpl == nil {
		return in, true
	}
	spec, present, err := unstructured.NestedFieldNoCopy(tmpl.Object, "spec")
	if err == nil && !present {
		return in, true
	}
	data, ok := spec.(map[string]any)
	if err != nil || !ok {
		return in, false
	}
	in.rules = rulesFromTemplate(tmpl)
	in.env, _ = contentEnvironmentFor(tmpl)
	if in.rules.failClosed || !in.readEnv(data, "base") {
		return in, false
	}
	for _, group := range []struct {
		id     string
		fields []string
	}{
		{"version", []string{"versions"}},
		{"custom", []string{"customVersion", "loaders"}},
	} {
		rows, ok := templateRows(data, group.fields...)
		if !ok {
			return in, false
		}
		for i, raw := range rows {
			v, valid := raw.(map[string]any)
			if !valid || !in.readEnv(v, fmt.Sprintf("%s/%d", group.id, i)) {
				return in, false
			}
		}
	}
	if !in.readProviderInputs(data) {
		return in, false
	}
	fields, ok := templateRows(data, "configSchema")
	if !ok {
		return in, false
	}
	for i, raw := range fields {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		provider := in.env.config[name].Credential()
		if !in.rules.password[name] {
			continue
		}
		for _, key := range []string{"default", "enum", "placeholder"} {
			if value := row[key]; value != nil && value != "" {
				if key == "enum" {
					items, ok := value.([]any)
					if !ok {
						return in, false
					}
					if len(items) == 0 {
						continue
					}
					for _, item := range items {
						if _, ok := item.(string); !ok {
							return in, false
						}
					}
				} else if _, ok := value.(string); !ok {
					return in, false
				}
				in.literals[fmt.Sprintf("config/%d/%s/%s", i, name, key)] = templateLiteral{row, key, provider}
			}
		}
	}
	return in, true
}

func (in *templateInputs) readProviderInputs(data map[string]any) bool {
	rcon, has, err := unstructured.NestedString(data, "rcon", "passwordSecretRef", "name")
	if err != nil || has && len(validation.IsDNS1123Subdomain(rcon)) != 0 {
		return false
	}
	if has {
		in.rconKey, _, err = unstructured.NestedString(data, "rcon", "passwordSecretRef", "key")
		if err != nil || len(validation.IsConfigMapKey(in.rconKey)) != 0 {
			return false
		}
		in.links["rcon"] = rcon
	}
	providers, ok := templateRows(data, "capabilities", "mods", "registry", "providers")
	if !ok {
		return false
	}
	for i, raw := range providers {
		row, valid := raw.(map[string]any)
		if !valid {
			return false
		}
		group := fmt.Sprintf("provider/%d", i)
		pack, _ := row["modpacks"].(map[string]any)
		if !in.readEnv(pack, group) {
			return false
		}
		if row["credentialsSecretRef"] != nil {
			name, _, err := unstructured.NestedString(row, "credentialsSecretRef", "name")
			if err != nil || len(validation.IsDNS1123Subdomain(name)) != 0 {
				return false
			}
			in.links[group] = name
		}
	}
	return true
}

// catalogTemplate is for broad readers and editors. Server-only and
// placement-only views apply their additional allowlists to this projection.
func catalogTemplate(obj *unstructured.Unstructured) *unstructured.Unstructured {
	out := obj.DeepCopy()
	clearTemplateControls(out)
	out.SetManagedFields(nil)
	unstructured.RemoveNestedField(out.Object, "metadata", "annotations", lastAppliedManifest)
	inputs, ok := templateCredentialInputs(out)
	if !ok {
		// A malformed environment cannot safely be displayed for editing.
		delete(out.Object, "spec")
		return out
	}
	for _, v := range inputs.literals {
		v.mask()
	}
	return out
}

func (in templateInputs) holdsCredentials() bool {
	return len(in.literals) > 0 || len(in.links) > 0 || len(in.rules.secretEnv) > 0 || len(in.rules.password) > 0
}

// The change must have exactly the workload configuration previously shown.
// Restore only matching values, leaving every presentation edit intact.
func (in templateInputs) restore(prior templateInputs) bool {
	if len(prior.literals) != len(in.literals) {
		return false
	}
	for id, old := range prior.literals {
		next, ok := in.literals[id]
		if !ok || next.key != old.key {
			return false
		}
		row := templateLiteral{key: old.key, row: map[string]any{}}
		row.mask()
		if !reflect.DeepEqual(next.row[next.key], row.row[row.key]) {
			return false
		}
		next.row[next.key] = old.row[old.key]
	}
	return true
}
