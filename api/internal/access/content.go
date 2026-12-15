package access

import (
	"context"
	"reflect"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// SameContentPolicy checks that a resolved download still has the same
// effective template, loader version and runtime paths.
func (s Server) SameContentPolicy(live Server) bool {
	if s.Object == nil || live.Object == nil || s.templateSpec == nil ||
		s.Target.Template != live.Target.Template || s.image != live.image || s.dataRoot != live.dataRoot {
		return false
	}
	version, found, err := unstructured.NestedString(s.Object.Object, "spec", "version")
	current, present, currentErr := unstructured.NestedString(live.Object.Object, "spec", "version")
	return err == nil && currentErr == nil && found == present && version == current &&
		reflect.DeepEqual(s.templateSpec, live.templateSpec)
}

// Match registryProviders. A repeated provider name would make the effective
// installation policy depend on iteration order, so no provider is selectable.
func contentProviders(rows []any) []map[string]any {
	seen := make(map[string]bool, len(rows))
	out := make([]map[string]any, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		name, _ := row["provider"].(string)
		if name == "" {
			continue
		}
		if seen[name] {
			return nil
		}
		seen[name] = true
		out = append(out, row)
	}
	return out
}

func providerPackMode(row map[string]any) string {
	packs, ok := row["modpacks"].(map[string]any)
	if !ok {
		return ""
	}
	if ref, _ := packs["refEnv"].(string); ref != "" {
		return "env"
	}
	return "deps"
}

func (s Server) contentAvailable(action string) bool {
	mods, ok, _ := unstructured.NestedMap(s.templateSpec, "capabilities", "mods")
	if !ok {
		return false
	}
	path, _, _ := unstructured.NestedString(mods, "path")
	if loaders, _, _ := unstructured.NestedMap(mods, "loaders"); len(loaders) > 0 {
		if s.Object == nil {
			return false
		}
		selected, _, _ := unstructured.NestedString(s.Object.Object, "spec", "version")
		entry, valid := versionEntry(s.templateSpec, selected)
		if !valid {
			return false
		}
		loader, _ := entry["loader"].(string)
		var found bool
		path, found, _ = unstructured.NestedString(loaders, loader, "path")
		if !found || path == "" {
			return false
		}
	}
	ids, _, _ := unstructured.NestedMap(mods, "idList")
	rows, _, _ := unstructured.NestedSlice(mods, "registry", "providers")
	providers := contentProviders(rows)
	switch action {
	case "content.view":
		return path != "" || ids != nil || len(providers) > 0
	case "content.browse":
		return len(providers) > 0 || ids != nil
	case "content.upload":
		return path != ""
	case "content.installUrl":
		hosts, _, _ := unstructured.NestedStringSlice(mods, "install", "allowedHosts")
		return path != "" && len(hosts) > 0
	case "content.remove":
		return path != "" || ids != nil
	case "content.update", "content.install":
		if ids != nil {
			return true
		}
		for _, p := range providers {
			only, _ := p["modpacksOnly"].(bool)
			// Dependency-mode packs install a resolved list of individual
			// mods. Environment-mode packs use a separate mutation.
			if path != "" && (!only || providerPackMode(p) == "deps") {
				return true
			}
		}
	case "content.packInstall", "content.packReplace":
		for _, p := range providers {
			if providerPackMode(p) == "env" {
				return true
			}
		}
	case "content.packRemove":
		// Removal must still work if a replacement template no longer
		// offers the installed pack's original provider.
		return len(rows) > 0
	}
	return false
}

// ContentDecision supplies body-dependent facts after the content adapter has
// resolved provider identities or diffed the stored ID/pack selection.
func ContentDecision(ctx context.Context, b Binding, id string, op sa.Operation, verified bool, effects []Request) Decision {
	g := b.Server.Gates(ctx)
	base := g.Resolve
	g.Resolve = func(req Request, a sa.Action) ([]Request, bool) {
		if req.Action == id && strings.HasPrefix(id, "content.") {
			return effects, verified && b.Server.contentAvailable(id)
		}
		return base(req, a)
	}
	return b.Snapshot.Decide(Request{Action: id, Operation: op}, g)
}
