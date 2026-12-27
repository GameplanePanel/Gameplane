package access

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ProvisionContentBinding evaluates an install on the future placement. Only
// the desired template, version, image and data path affect the runtime.
// Owner, UID, revision annotations and grants from a clone or restore source
// must never supply authority or select a historical template here.
func (rt Runtime) ProvisionContentBinding(ctx context.Context, actor int64, cl, ns string, desired *unstructured.Unstructured) (Binding, error) {
	caller := auth.UserFromContext(ctx)
	if rt.Registry == nil || rt.Store == nil || caller == nil || caller.ID != actor || actor <= 0 || desired == nil || ns == "*" ||
		desired.GetNamespace() != "" && desired.GetNamespace() != ns || len(validation.IsDNS1123Subdomain(desired.GetName())) != 0 {
		return Binding{}, db.ErrAccessConflict
	}
	name, _, err := unstructured.NestedString(desired.Object, "spec", "templateRef", "name")
	if err != nil || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return Binding{}, db.ErrAccessConflict
	}
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"templateRef": map[string]any{"name": name}}}}
	obj.SetNamespace(ns)
	obj.SetName(desired.GetName())
	for _, path := range [][]string{{"spec", "version"}, {"spec", "image"}, {"spec", "storage", "mountPath"}} {
		v, found, err := unstructured.NestedString(desired.Object, path...)
		if err != nil {
			return Binding{}, db.ErrAccessConflict
		}
		if found {
			if err := unstructured.SetNestedField(obj.Object, v, path...); err != nil {
				return Binding{}, fmt.Errorf("set provisioning runtime: %w", err)
			}
		}
	}
	if cv, found, err := unstructured.NestedMap(desired.Object, "spec", "customVersion"); err != nil {
		return Binding{}, db.ErrAccessConflict
	} else if found {
		if err := unstructured.SetNestedMap(obj.Object, cv, "spec", "customVersion"); err != nil {
			return Binding{}, fmt.Errorf("set custom version: %w", err)
		}
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil {
		return Binding{}, fmt.Errorf("verify content placement: %w", err)
	}
	k, ok := rt.Registry.Get(cl)
	if !ok || k == nil || k.Dynamic == nil {
		return Binding{}, db.ErrAccessConflict
	}
	tmpl, err := k.EffectiveGameTemplate(ctx, obj)
	if err != nil {
		return Binding{}, fmt.Errorf("resolve provisioning template: %w", err)
	}
	if tmpl == nil || tmpl.GetUID() == "" || tmpl.GetDeletionTimestamp() != nil || tmpl.GetName() != name || tmpl.GetNamespace() != "" {
		return Binding{}, db.ErrAccessConflict
	}
	spec, found, err := unstructured.NestedMap(tmpl.Object, "spec")
	if err != nil || !found {
		return Binding{}, db.ErrAccessConflict
	}
	image, root := effectiveRuntime(obj, spec)
	if image == "" || root == "" {
		return Binding{}, db.ErrAccessConflict
	}
	b, err := rt.ProvisionBinding(ctx, actor, cl, ns, obj.GetName())
	if err != nil {
		return Binding{}, err
	}
	current, ok := rt.Registry.Get(cl)
	if !ok || current != k || id.RegistrationUID != b.Server.Target.RegistrationUID || id.NamespaceUID != b.Server.Target.NamespaceUID {
		return Binding{}, db.ErrAccessConflict
	}
	b.Server.Object, b.Server.templateSpec, b.Server.templateUID = obj, spec, string(tmpl.GetUID())
	b.Server.image, b.Server.dataRoot = image, root
	return b, nil
}

// SameContentPolicy checks that a resolved download still has the same
// effective template, loader version and runtime paths.
func (s Server) SameContentPolicy(live Server) bool {
	return s.Target.Template == live.Target.Template && s.SameContentRuntime(live)
}

// SameContentRuntime compares the installation and execution inputs for a
// clone or restore. The destination must independently authorize the action.
func (s Server) SameContentRuntime(live Server) bool {
	if s.Object == nil || live.Object == nil || s.templateSpec == nil ||
		s.templateUID == "" || s.templateUID != live.templateUID || s.image != live.image || s.dataRoot != live.dataRoot {
		return false
	}
	version, valid := SelectedVersion(s.Object)
	current, liveValid := SelectedVersion(live.Object)
	return valid && liveValid && version == current &&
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
	entry, valid := runtimeVersion(s.Object, s.templateSpec)
	if !valid {
		return false
	}
	if loaders, _, _ := unstructured.NestedMap(mods, "loaders"); len(loaders) > 0 {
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
