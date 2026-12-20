package handlers

import (
	"context"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A placement may submit only the templates and security fields selected in
// its exact workload. Recheck after polling the catalog before exposing data.
func allowedPlacement(ctx context.Context, read *collectionRead, ns string, templates []unstructured.Unstructured) (fleetPlacement, error) {
	rt := access.RuntimeFrom(ctx)
	caller := auth.UserFromContext(ctx)
	if read == nil || !accessRuntimeReady(rt) || rt != read.rt || caller == nil || !read.pin.Current(rt.Registry, read.id.Cluster) {
		return fleetPlacement{}, errScopeChanged
	}
	cl := read.id.Cluster
	var ids, fields map[string]bool
	// Read deployment rights and their selected UIDs in one SQL snapshot.
	// A namespace or client replacement must invalidate the entire result.
	u, err := currentWorkloadRead(ctx, rt, read.k, cl, ns, workloadReadCheck{placement: true, verify: func(id scope.WorkloadIdentity, q db.Reader) error {
		if read.id.RegistrationUID != id.RegistrationUID {
			return errScopeChanged
		}
		var err error
		if caller.Can("templates:use", true, cl, ns) {
			ids, err = auth.SelectedFleetTargets(ctx, q, caller.ID, id, "templates:use")
			if err != nil {
				return err
			}
		}
		if caller.Can("servers:security", true, cl, ns) {
			fields, err = auth.SelectedFleetTargets(ctx, q, caller.ID, id, "servers:security")
		}
		return err
	}})
	if err != nil || !read.pin.Current(rt.Registry, cl) {
		return fleetPlacement{}, errScopeChanged
	}
	out := fleetPlacement{Cluster: cl, Namespace: ns, SecurityFields: []string{}, TemplatesLimited: !u.Can("templates:read", true, cl, "")}
	if out.TemplatesLimited {
		if !u.Can("templates:use", true, cl, ns) {
			return fleetPlacement{}, nil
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
		return out, nil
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
	return out, nil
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
