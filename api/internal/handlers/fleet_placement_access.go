package handlers

import (
	"context"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A placement may submit only the templates and security fields selected in
// its exact workload. Recheck after polling the catalog before exposing data.
func allowedPlacement(ctx context.Context, u *auth.User, c fleetCluster, ns string, templates []unstructured.Unstructured) (fleetPlacement, error) {
	out := fleetPlacement{Cluster: c.id, Namespace: ns, SecurityFields: []string{}}
	rt := access.RuntimeFrom(ctx)
	if rt != nil {
		live, err := currentWorkloadRead(ctx, rt, c.k, c.id, ns, workloadReadCheck{placement: true, verify: func(id scope.WorkloadIdentity, _ db.Reader) error {
			if c.registration != "" && c.registration != id.RegistrationUID {
				return errScopeChanged
			}
			return nil
		}})
		if err != nil {
			return fleetPlacement{}, err
		}
		if !live.Can("templates:read", true, c.id, "") && !live.Can("templates:use", true, c.id, ns) {
			return fleetPlacement{}, nil
		}
		u = live
	}
	out.TemplatesLimited = !u.Can("templates:read", true, c.id, "")
	if out.TemplatesLimited {
		ids, err := selectedUIDs(ctx, rt, u, c.id, ns, "templates:use")
		if err != nil {
			return out, err
		}
		for _, obj := range templates {
			if obj.GetUID() != "" && ids[string(obj.GetUID())] {
				out.Templates = append(out.Templates, placementTemplate(obj))
			}
		}
	} else {
		out.Templates = templates
	}
	fields, err := selectedUIDs(ctx, rt, u, c.id, ns, "servers:security")
	if err != nil {
		return out, err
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
