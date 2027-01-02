package access

import (
	"context"
	"path"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// DisplayTemplate returns the fields the caller's server controls render from
// the same effective template used to authorize those controls.
func (s Server) DisplayTemplate(ctx context.Context, snapshot Snapshot) map[string]any {
	name, _, _ := unstructured.NestedString(s.Object.Object, "spec", "templateRef", "name")
	spec := displayFields(s.templateSpec, "displayName", "consoleMode")
	if proto, found, _ := unstructured.NestedString(s.templateSpec, "rcon", "protocol"); found {
		spec["rcon"] = map[string]any{"protocol": proto}
	}
	caps := map[string]any{}
	gates := s.Gates(ctx)
	can := func(id string, sel sa.Selector) bool {
		return snapshot.Decide(s.Request(id, sel, Projection(id)), gates).Status == Permitted
	}
	// Separate the presence of a game log from its private path. A pod
	// can still have live output or history without a configured file.
	if s.hasGameLog() && (can("logs.live", sa.Selector{}) || can("logs.history", sa.Selector{}) || can("logs.download", sa.Selector{})) {
		spec["hasGameLog"] = true
	}
	definitions, _, _ := unstructured.NestedSlice(s.templateSpec, "capabilities", "actions")
	actions := []any{}
	for _, raw := range definitions {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		req := s.Request("actions.run", sa.Selector{ActionID: id}, Projection("actions.run"))
		decision := snapshot.Decide(req, gates)
		if id == "" || decision.Status != Permitted {
			continue
		}
		action := displayFields(row, "id", "displayName", "description", "icon", "transport", "group", "danger", "confirm")
		// Classify only the permitted command. Never expose command text or
		// trust a button ID or display metadata to assert a moderation effect.
		s.addCommandHint(action, decision)
		params, _, _ := unstructured.NestedSlice(row, "params")
		fields := []any{}
		for _, p := range params {
			param, _ := p.(map[string]any)
			field := displayFields(param, "name", "displayName", "description", "type", "default", "enum", "required")
			if metric, ok := param["currentFrom"].(string); ok && can("metrics.view", sa.Selector{Field: metric}) {
				field["currentFrom"] = metric
			}
			fields = append(fields, field)
		}
		action["params"] = fields
		actions = append(actions, action)
	}
	caps["actions"] = actions
	metrics, _, _ := unstructured.NestedSlice(s.templateSpec, "capabilities", "status", "metrics")
	allowed := []any{}
	for _, raw := range metrics {
		metric, _ := raw.(map[string]any)
		if id, ok := metric["id"].(string); ok && can("metrics.view", sa.Selector{Field: id}) {
			allowed = append(allowed, displayFields(metric, "id", "displayName", "unit"))
		}
	}
	caps["status"] = map[string]any{"metrics": allowed}
	versionView := can("settings.version.view", sa.Selector{Field: "version"})
	if versionView {
		for key, value := range s.VersionChoices() {
			spec[key] = value
		}
	}
	if can("content.view", sa.Selector{}) || can("content.browse", sa.Selector{}) {
		mods, found, _ := unstructured.NestedMap(s.templateSpec, "capabilities", "mods")
		if found {
			view := displayMods(mods)
			if !versionView {
				s.addActiveLoader(view)
			}
			caps["mods"] = view
		}
	}
	spec["capabilities"] = caps
	return map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate", "metadata": map[string]any{"name": name}, "spec": spec}
}

// The content tab must resolve the current mod volume even when the
// version field is private. An empty hint rules out assuming the default.
func (s Server) addActiveLoader(mods map[string]any) {
	entry, _ := runtimeVersion(s.Object, s.templateSpec)
	loader, _ := entry["loader"].(string)
	mods["activeLoader"] = loader
}

func (s Server) addCommandHint(row map[string]any, decision Decision) {
	if decision.ConsoleShortcut {
		row["consoleShortcut"] = true
		return
	}
	if effect, ok := s.NamedCommand(decision.Request.Selector.ActionID); ok && isModeration(effect) {
		row["moderation"] = strings.TrimPrefix(effect, "players.")
	}
}

// Match the Linux agent's lexical root check. The agent checks the actual
// file and each parent on open, including after rotations.
func (s Server) hasGameLog() bool {
	log, _ := s.templateSpec["logPath"].(string)
	if strings.TrimSpace(log) == "" || strings.ContainsRune(log, 0) || !path.IsAbs(s.dataRoot) {
		return false
	}
	root := path.Clean(s.dataRoot)
	file := path.Clean(log)
	if !path.IsAbs(file) {
		file = path.Join(root, file)
	}
	return file != root && strings.HasPrefix(file, strings.TrimSuffix(root, "/")+"/")
}

// WithControlHints decorates only a full effective-template response for an
// already authorized catalog reader. Keep the cached object and digest inputs
// unchanged. A marker in the original document is never authoritative.
func (b Binding) WithControlHints(ctx context.Context, tmpl *unstructured.Unstructured) *unstructured.Unstructured {
	if tmpl == nil {
		return nil
	}
	out := tmpl.DeepCopy()
	unstructured.RemoveNestedField(out.Object, "spec", "hasGameLog")
	redactEffectiveCredentials(out)
	actions, _, _ := unstructured.NestedFieldNoCopy(out.Object, "spec", "capabilities", "actions")
	rows, _ := actions.([]any)
	gates := b.Server.Gates(ctx)
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		delete(row, "moderation")
		delete(row, "consoleShortcut")
		id, _ := row["id"].(string)
		if id == "" || !b.Server.SameCommand(tmpl, id) {
			continue
		}
		req := b.Server.Request("actions.run", sa.Selector{ActionID: id}, Projection("actions.run"))
		if decision := b.Snapshot.Decide(req, gates); decision.Status == Permitted {
			b.Server.addCommandHint(row, decision)
		}
	}
	mods, _, _ := unstructured.NestedFieldNoCopy(out.Object, "spec", "capabilities", "mods")
	if m, ok := mods.(map[string]any); ok && m != nil {
		delete(m, "activeLoader")
		if !b.CanViewVersion(ctx) {
			for _, action := range []string{"content.view", "content.browse"} {
				if b.Snapshot.Decide(b.Server.Request(action, sa.Selector{}, Projection(action)), gates).Status == Permitted {
					b.Server.addActiveLoader(m)
					break
				}
			}
		}
	}
	providers, _, _ := unstructured.NestedFieldNoCopy(out.Object, "spec", "capabilities", "mods", "registry", "providers")
	rows, _ = providers.([]any)
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		packs, _ := row["modpacks"].(map[string]any)
		delete(packs, "mode")
	}
	for _, row := range contentProviders(rows) {
		if packs, ok := row["modpacks"].(map[string]any); ok && packs != nil {
			packs["mode"] = providerPackMode(row)
		}
	}
	return out
}

// An effective template is read-only. Key aliases can be populated in the
// schema, base environment, selected versions or a pack provider's env list.
func redactEffectiveCredentials(out *unstructured.Unstructured) {
	out.SetManagedFields(nil)
	unstructured.RemoveNestedField(out.Object, "metadata", "annotations", "kubectl.kubernetes.io/last-applied-configuration")
	spec, _ := out.Object["spec"].(map[string]any)
	secretEnv, secretFields, valid := sa.TemplatePasswords(spec)
	schema, _ := spec["configSchema"].([]any)
	for _, raw := range schema {
		field, _ := raw.(map[string]any)
		delete(field, "contentControl")
		name, _ := field["name"].(string)
		if field != nil && (!valid || secretFields[name]) {
			field["type"] = "password"
			delete(field, "default")
			delete(field, "enum")
			delete(field, "placeholder")
		}
	}
	redact := func(row map[string]any) {
		env, _ := row["env"].([]any)
		for _, raw := range env {
			v, _ := raw.(map[string]any)
			name, _ := v["name"].(string)
			if !valid || secretEnv[name] {
				delete(v, "value")
				delete(v, "valueFrom")
			}
		}
	}
	redact(spec)
	for _, fields := range [][]string{{"versions"}, {"customVersion", "loaders"}} {
		entries, _, _ := unstructured.NestedFieldNoCopy(spec, fields...)
		rows, _ := entries.([]any)
		for _, raw := range rows {
			v, _ := raw.(map[string]any)
			redact(v)
		}
	}
	providers, _, _ := unstructured.NestedFieldNoCopy(spec, "capabilities", "mods", "registry", "providers")
	rows, _ := providers.([]any)
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		pack, _ := row["modpacks"].(map[string]any)
		redact(pack)
	}
}

func displayFields(row map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		switch value := row[key].(type) {
		case string, bool, int64, float64:
			out[key] = value
		case []any:
			// Unstructured deep copies require []any, even for string lists.
			var values []any
			for _, item := range value {
				if text, ok := item.(string); ok {
					values = append(values, text)
				}
			}
			out[key] = values
		}
	}
	return out
}

func displayMods(mods map[string]any) map[string]any {
	out := displayFields(mods, "path", "extensions")
	for _, key := range []string{"install", "idList"} {
		if block, found, _ := unstructured.NestedMap(mods, key); found {
			out[key] = displayFields(block, "maxSizeMB")
		}
	}
	loaders, _, _ := unstructured.NestedMap(mods, "loaders")
	if len(loaders) > 0 {
		visible := map[string]any{}
		for id, raw := range loaders {
			if row, ok := raw.(map[string]any); ok && strings.TrimSpace(id) != "" {
				visible[id] = displayFields(row, "path", "displayName", "extensions")
			}
		}
		out["loaders"] = visible
	}
	providers, found, _ := unstructured.NestedSlice(mods, "registry", "providers")
	if found {
		rows := []any{}
		for _, row := range contentProviders(providers) {
			safe := displayFields(row, "provider", "community", "steamAppID", "curseforgeGameID", "nexusGameDomain")
			if only, ok := row["modpacksOnly"].(bool); ok {
				safe["modpacksOnly"] = only
			}
			// Match registryProviders without disclosing environment names,
			// key references, installation paths or arbitrary pack metadata.
			if mode := providerPackMode(row); mode != "" {
				packs, _ := row["modpacks"].(map[string]any)
				view := displayFields(packs, "loaders")
				view["mode"] = mode
				safe["modpacks"] = view
			}
			rows = append(rows, safe)
		}
		out["registry"] = map[string]any{"providers": rows}
	}
	return out
}
