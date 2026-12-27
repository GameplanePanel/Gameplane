package controller

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// The API stamps this reserved annotation with a clone's inherited password
// keys in the same Create as its config. Keep the format in step with api/kube.
const protectedConfigKeysAnnotation = "gameplane.local/protected-config-keys"

func protectedConfigKeys(gs *gameplanev1alpha1.GameServer) ([]string, error) {
	raw, found := gs.Annotations[protectedConfigKeysAnnotation]
	if !found {
		return nil, nil
	}
	var keys []string
	if err := json.Unmarshal([]byte(raw), &keys); err != nil || keys == nil {
		return nil, errors.New("invalid protected config metadata")
	}
	for _, key := range keys {
		if key == "" {
			return nil, errors.New("invalid protected config metadata")
		}
	}
	return keys, nil
}

var errCredentialTransition = errors.New("template revision would expose a stored password; clear or remove the protected value before adopting this revision")

// Match panel redaction on the effective template, including RCON and
// provider keys exported through ordinary-looking configuration fields.
func credentialAliases(tmpl *gameplanev1alpha1.GameTemplate) (env, fields map[string]bool, ok bool) {
	if tmpl == nil {
		return nil, nil, false
	}
	spec, err := templateAccessSpec(tmpl)
	if err != nil {
		return nil, nil, false
	}
	return sa.TemplatePasswords(spec)
}

type credentialRecipient struct {
	env            string
	typed, console bool
	providers      []string
}

func credentialRecipients(tmpl *gameplanev1alpha1.GameTemplate, env, fields map[string]bool) (map[string]credentialRecipient, map[string]credentialRecipient) {
	names := map[string]credentialRecipient{}
	for name := range env {
		names[name] = credentialRecipient{env: name, console: tmpl.Spec.RCON != nil && tmpl.Spec.RCON.PasswordEnv == name}
	}
	for _, p := range modpackProviders(tmpl) {
		if name := p.Modpacks.APIKeyEnv; name != "" {
			role := names[name]
			role.providers = append(role.providers, p.Provider)
			names[name] = role
		}
	}
	for _, role := range names {
		slices.Sort(role.providers)
	}
	keys := map[string]credentialRecipient{}
	for _, f := range tmpl.Spec.ConfigSchema {
		if !fields[f.Name] {
			continue
		}
		var role credentialRecipient
		if f.Target != "file" {
			role = names[configEnvName(f)]
		}
		role.typed = f.Type == "password"
		keys[f.Name] = role
	}
	return names, keys
}

// Keep the same credential recipient through admission and the final pin
// update. Never publish a raw override by retiring a previously secret alias.
func validateTemplatePasswordTransition(gs *gameplanev1alpha1.GameServer, previous, target *gameplanev1alpha1.GameTemplate) error {
	protected, err := protectedConfigKeys(gs)
	if err != nil {
		return err
	}
	if len(gs.Spec.Config) == 0 && len(gs.Spec.Env) == 0 {
		return nil
	}
	env, fields, valid := credentialAliases(target)
	if !valid {
		return errCredentialTransition
	}
	for _, key := range protected {
		if gs.Spec.Config[key] != "" && !fields[key] {
			return errCredentialTransition
		}
	}
	if previous == nil {
		return nil
	}
	oldEnv, oldFields, valid := credentialAliases(previous)
	if !valid {
		return errCredentialTransition
	}
	before, prior := credentialRecipients(previous, oldEnv, oldFields)
	after, next := credentialRecipients(target, env, fields)
	for key, value := range gs.Spec.Config {
		if value != "" && !reflect.DeepEqual(prior[key], next[key]) {
			return errCredentialTransition
		}
	}
	for _, v := range gs.Spec.Env {
		if (v.Value != "" || v.ValueFrom != nil) && !reflect.DeepEqual(before[v.Name], after[v.Name]) {
			return errCredentialTransition
		}
	}
	return nil
}

// Release inherited classification only when the same optimistic update commits
// the target pin with an empty/absent value. A concurrent secret edit conflicts.
func pruneEmptyProtectedConfigKeys(gs *gameplanev1alpha1.GameServer) error {
	keys, err := protectedConfigKeys(gs)
	if err != nil {
		return err
	}
	var retained []string
	for _, key := range keys {
		if gs.Spec.Config[key] != "" {
			retained = append(retained, key)
		}
	}
	if len(retained) == 0 {
		delete(gs.Annotations, protectedConfigKeysAnnotation)
		return nil
	}
	data, err := json.Marshal(retained)
	if err != nil {
		return err
	}
	gs.Annotations[protectedConfigKeysAnnotation] = string(data)
	return nil
}
