package handlers

import (
	"context"
	"database/sql"
	"maps"
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type contentEnvironment struct {
	raw                         map[string]sa.ContentAlias
	config                      map[string]sa.ContentConfigRule
	passwordEnv, passwordFields map[string]bool
}

func contentEnvironmentFor(tmpl *unstructured.Unstructured) (contentEnvironment, bool) {
	if tmpl == nil {
		return contentEnvironment{}, false
	}
	// The alias readers only inspect the spec and build their own maps.
	// An absent spec has no aliases, but an explicit null is malformed.
	raw, present := tmpl.Object["spec"]
	spec, isMap := raw.(map[string]any)
	if present && (!isMap || spec == nil) {
		return contentEnvironment{}, false
	}
	env, ok := sa.ModEnvironmentAliases(spec)
	fields, valid := sa.ModConfigurationAliases(spec)
	passwords, keys, typed := sa.PasswordAliases(spec)
	rcon, aliases, console := sa.RCONAliases(spec)
	if !ok || !valid || !typed || !console {
		return contentEnvironment{}, false
	}
	if rcon != "" {
		passwords[rcon] = true
	}
	maps.Copy(keys, aliases)
	return contentEnvironment{raw: env, config: fields, passwordEnv: passwords, passwordFields: keys}, true
}

// Raw overrides bypass the write-only setting and the operator's Secret
// handling. Preserve an unchanged list on existing servers, never on copies.
func (e contentEnvironment) rawPassword(env []any) bool {
	for _, raw := range env {
		row, _ := raw.(map[string]any)
		name, _ := row["name"].(string)
		if e.passwordEnv[name] {
			return true
		}
	}
	return false
}

func (e contentEnvironment) configured(config map[string]any) sa.ContentAlias {
	var disabled sa.ContentAlias
	for key, value := range config {
		if rule := e.config[key]; !rule.Allows(value) {
			disabled |= rule.Alias
		}
	}
	return disabled
}

func (e contentEnvironment) rawEffects(env []any) (sa.ContentAlias, bool) {
	var effects sa.ContentAlias
	for _, item := range env {
		row, _ := item.(map[string]any)
		name, _ := row["name"].(string)
		if name == "" {
			return 0, false
		}
		effects |= e.raw[name]
	}
	return effects, true
}

// Never dispatch a legacy override as a second, unreviewed request. The
// admitted source and current template may name different environment keys.
// A clone strips covered overrides from both, while the CSI worker uses the
// source revision and must interpret every raw alias exactly as the API does.
func prepareContentEnvironment(ctx context.Context, k *kube.Client, desired, source *unstructured.Unstructured, csi bool) bool {
	if access.RuntimeFrom(ctx) == nil {
		return true
	}
	env, _, envErr := unstructured.NestedSlice(desired.Object, "spec", "env")
	config, _, configErr := unstructured.NestedMap(desired.Object, "spec", "config")
	if envErr != nil || configErr != nil {
		return false
	}
	if len(env) == 0 && len(config) == 0 {
		return true
	}
	tmpl, err := k.EffectiveGameTemplate(ctx, desired)
	next, ok := contentEnvironmentFor(tmpl)
	if err != nil || !ok || next.rawPassword(env) || next.configured(config) != 0 {
		return false
	}
	if source == nil {
		effects, valid := next.rawEffects(env)
		return valid && effects == 0
	}
	tmpl, err = k.EffectiveGameTemplate(ctx, source)
	old, ok := contentEnvironmentFor(tmpl)
	if err != nil || !ok || old.rawPassword(env) || old.configured(config) != 0 || csi && (!maps.Equal(old.raw, next.raw) || !maps.Equal(old.config, next.config)) {
		return false
	}
	for key, kind := range old.raw {
		next.raw[key] |= kind
	}
	choice, valid := readInitialContent(desired)
	if !valid {
		return false
	}
	filtered, ok := sa.FilterCopiedContentEnv(env, next.raw, choice.pack != nil, len(choice.ids) > 0)
	if !ok {
		return false
	}
	if len(filtered) == len(env) {
		return true
	}
	if len(filtered) == 0 {
		unstructured.RemoveNestedField(desired.Object, "spec", "env")
		return true
	}
	return unstructured.SetNestedSlice(desired.Object, filtered, "spec", "env") == nil
}

// Recheck the cleaned copy against the template that is actually about to
// authorize installation. No raw overrides should remain after filtering.
func safeInitialEnvironment(tmpl, obj *unstructured.Unstructured) bool {
	e, ok := contentEnvironmentFor(tmpl)
	env, _, envErr := unstructured.NestedSlice(obj.Object, "spec", "env")
	config, _, configErr := unstructured.NestedMap(obj.Object, "spec", "config")
	raw, valid := e.rawEffects(env)
	return ok && envErr == nil && configErr == nil && valid && raw == 0 && !e.rawPassword(env) && e.configured(config) == 0
}

// A provider key is a panel credential even if an older config exposed it
// through an ordinary environment input. Neither a service credential nor
// an old request snapshot can authorize a new link or its removal.
func canChangeRegistryKey(ctx context.Context, effect string) bool {
	caller := auth.UserFromContext(ctx)
	rt := access.RuntimeFrom(ctx)
	if !isPanelSession(ctx) || !rbac.SectionAllowed(caller, "modRegistries", effect) || rt == nil || rt.Store == nil {
		return false
	}
	tx, err := rt.Store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback() }()
	current, err := currentScopeActor(ctx, tx, caller.ID, nil)
	return err == nil && rbac.SectionAllowed(current.user, "modRegistries", effect) && tx.Commit() == nil
}

// A legacy removal has independent content and restart effects. If removing
// the override could also activate a hidden structured selection, its own
// catalog and installation checks cannot be bypassed via settings.
func permitLegacyRemoval(ctx context.Context, b access.Binding, kind sa.ContentAlias) bool {
	if kind.Credential() && !canChangeRegistryKey(ctx, "removeCredential") {
		return false
	}
	obj := b.Server.Object
	for _, step := range []struct {
		kind   sa.ContentAlias
		action string
	}{
		{sa.IDAlias, "content.remove"}, {sa.PackAlias, "content.packRemove"},
	} {
		if kind&step.kind == 0 {
			continue
		}
		if step.kind == sa.IDAlias && len(readModIDs(obj)) > 0 || step.kind == sa.PackAlias && currentModpack(obj) != nil {
			return false
		}
		effects := []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}
		if access.ContentDecision(ctx, b, step.action, access.Projection(step.action), true, effects).Status != access.Permitted {
			return false
		}
	}
	return true
}

func contentSettingAllowed(ctx context.Context, b access.Binding, field string, value any) bool {
	e, ok := contentEnvironmentFor(b.Server.ContentTemplate())
	if !ok {
		return false
	}
	rule := e.config[field]
	if rule.Alias == 0 {
		return true
	}
	prev, _, err := unstructured.NestedFieldNoCopy(b.Server.Object.Object, "spec", "config", field)
	if err != nil || !rule.Allows(value) {
		return false
	}
	if rule.Allows(prev) {
		return true
	}
	env, _, err := unstructured.NestedSlice(b.Server.Object.Object, "spec", "env")
	effects, valid := e.rawEffects(env)
	return err == nil && valid && effects&rule.Alias == 0 && permitLegacyRemoval(ctx, b, rule.Alias)
}

// Keep unrelated settings round trips working. Changing a raw alias,
// inserting a duplicate, or reordering references can change the command
// produced by the kubelet even when the last stored string looks identical.
func rawContentDiff(r *http.Request, b access.Binding, desired *unstructured.Unstructured) bool {
	before, _, oldErr := unstructured.NestedSlice(b.Server.Object.Object, "spec", "env")
	after, _, newErr := unstructured.NestedSlice(desired.Object, "spec", "env")
	if oldErr != nil || newErr != nil {
		return false
	}
	if reflect.DeepEqual(before, after) {
		return true
	}
	e, ok := contentEnvironmentFor(b.Server.ContentTemplate())
	previous, valid := e.rawEffects(before)
	next, current := e.rawEffects(after)
	if !ok || !valid || !current || next != 0 || e.rawPassword(before) || e.rawPassword(after) {
		return false
	}
	if previous == 0 {
		return true
	}
	config, _, err := unstructured.NestedMap(b.Server.Object.Object, "spec", "config")
	return err == nil && e.configured(config)&previous == 0 && permitLegacyRemoval(r.Context(), b, previous)
}

func contentSelectionSafe(b access.Binding, kind sa.ContentAlias) bool {
	obj := b.Server.Object
	config, _, configErr := unstructured.NestedMap(obj.Object, "spec", "config")
	env, _, envErr := unstructured.NestedSlice(obj.Object, "spec", "env")
	if envErr != nil || configErr != nil {
		return false
	}
	if len(env) == 0 && len(config) == 0 {
		return true
	}
	e, ok := contentEnvironmentFor(b.Server.ContentTemplate())
	raw, valid := e.rawEffects(env)
	// The managed pack path always filters stale raw pack variables, even
	// after removal. Explicit schema fields are still part of the runtime.
	if _, has, _ := unstructured.NestedMap(obj.Object, "status", "modpack"); has || currentModpack(obj) != nil {
		raw &^= sa.PackAlias
	}
	return ok && valid && (raw|e.configured(config))&kind == 0
}
