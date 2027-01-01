package handlers

import (
	"context"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A read-only query may list the templates the caller could deploy. Keep
// creation authority separate from the permissions projected for MCP.
type placementSelection struct {
	read        *collectionRead
	ids, fields map[string]bool
}

// The second result reports a namespace that is confirmed missing.
func beginPlacement(ctx context.Context, cluster *collectionRead, ns string) (selected *placementSelection, absent bool) {
	rt := access.RuntimeFrom(ctx)
	caller := auth.UserFromContext(ctx)
	if cluster == nil || !accessRuntimeReady(rt) || rt != cluster.rt || caller == nil || !cluster.pin.Current(rt.Registry, cluster.id.Cluster) || cluster.k.Dynamic == nil {
		return nil, false
	}
	cl := cluster.id.Cluster
	read, absent := verifyTypedCollection(ctx, rt, cluster.k, cl, ns)
	if read == nil || read.id.RegistrationUID != cluster.id.RegistrationUID || !cluster.pin.Current(rt.Registry, cl) {
		return nil, absent
	}
	selected = &placementSelection{read: read}
	read.allow = func(ctx context.Context, actor scopeActor, q db.Reader) bool {
		eligible := func(key string) bool { return caller.Can(key, true, cl, ns) && actor.can(read.id, key) }
		if !eligible("servers:create") && !eligible("servers:write") {
			return false
		}
		var err error
		if eligible("templates:use") {
			selected.ids, err = auth.SelectedFleetTargets(ctx, q, caller.ID, read.id, "templates:use")
			if err != nil {
				return false
			}
		}
		if eligible("servers:security") {
			selected.fields, err = auth.SelectedFleetTargets(ctx, q, caller.ID, read.id, "servers:security")
		}
		return err == nil
	}
	return selected, false
}

func (p *placementSelection) project(u *auth.User, templates []unstructured.Unstructured) fleetPlacement {
	if u == nil {
		return fleetPlacement{}
	}
	cl, ns := p.read.id.Cluster, p.read.id.Namespace
	ids, fields := p.ids, p.fields
	out := fleetPlacement{Cluster: cl, Namespace: ns, SecurityFields: []string{}, TemplatesLimited: !u.Can("templates:read", true, cl, "")}
	if out.TemplatesLimited {
		if !u.Can("templates:use", true, cl, ns) {
			return fleetPlacement{}
		}
		for _, obj := range templates {
			if obj.GetUID() != "" && ids[string(obj.GetUID())] {
				out.Templates = append(out.Templates, placementTemplate(obj))
			}
		}
	} else {
		out.Templates = templates
	}
	if !u.Can("servers:security", true, cl, ns) {
		return out
	}
	if u.IsPrimaryAdmin() {
		def, _ := rbac.LookupFleetPermission("servers:security")
		fields = make(map[string]bool, len(def.Selection.Fields))
		for _, field := range def.Selection.Fields {
			fields[field] = true
		}
	}
	for _, field := range sa.StaticFields("settings.security.edit") {
		if fields[field] {
			out.SecurityFields = append(out.SecurityFields, field)
		}
	}
	slices.Sort(out.SecurityFields)
	return out
}

// Only the panel computes these hints. Neither a template author nor a
// round-tripped placement view can add controls to the original schema.
func clearTemplateControls(obj *unstructured.Unstructured) {
	fields, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "configSchema")
	rows, _ := fields.([]any)
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		delete(row, "contentControl")
		delete(row, "removalOnly")
	}
}
