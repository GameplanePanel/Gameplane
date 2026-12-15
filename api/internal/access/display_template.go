package access

import (
	"context"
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
	definitions, _, _ := unstructured.NestedSlice(s.templateSpec, "capabilities", "actions")
	actions := []any{}
	for _, raw := range definitions {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		if id == "" || !can("actions.run", sa.Selector{ActionID: id}) {
			continue
		}
		action := displayFields(row, "id", "displayName", "description", "icon", "transport", "group", "danger", "confirm")
		// Classify only the permitted command. Never expose command text or
		// trust a button ID or display metadata to assert a moderation effect.
		if effect, ok := s.NamedCommand(id); ok {
			switch effect {
			case "players.kick", "players.ban", "players.unban":
				action["moderation"] = strings.TrimPrefix(effect, "players.")
			}
		}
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
	if can("content.view", sa.Selector{}) || can("content.browse", sa.Selector{}) {
		mods, found, _ := unstructured.NestedMap(s.templateSpec, "capabilities", "mods")
		if found {
			caps["mods"] = displayMods(mods)
			versions, _, _ := unstructured.NestedSlice(s.templateSpec, "versions")
			view := []any{}
			for _, raw := range versions {
				version, _ := raw.(map[string]any)
				view = append(view, displayFields(version, "id", "displayName", "loader", "default"))
			}
			spec["versions"] = view
		}
	}
	spec["capabilities"] = caps
	return map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate", "metadata": map[string]any{"name": name}, "spec": spec}
}

func displayFields(row map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, key := range keys {
		switch value := row[key].(type) {
		case string, bool, int64, float64:
			out[key] = value
		case []any:
			var values []string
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
		seen := make(map[string]bool, len(providers))
		for _, raw := range providers {
			row, _ := raw.(map[string]any)
			name, _ := row["provider"].(string)
			if name == "" {
				continue
			}
			if seen[name] {
				return out
			}
			seen[name] = true
			safe := displayFields(row, "provider", "community", "steamAppID", "curseforgeGameID", "nexusGameDomain")
			if only, ok := row["modpacksOnly"].(bool); ok {
				safe["modpacksOnly"] = only
			}
			// Match registryProviders without disclosing environment names,
			// key references, installation paths or arbitrary pack metadata.
			if packs, ok := row["modpacks"].(map[string]any); ok {
				mode := "deps"
				if ref, _ := packs["refEnv"].(string); ref != "" {
					mode = "env"
				}
				safe["modpacks"] = map[string]any{"mode": mode}
			}
			rows = append(rows, safe)
		}
		out["registry"] = map[string]any{"providers": rows}
	}
	return out
}
