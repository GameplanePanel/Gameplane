package handlers

import (
	"context"
	"database/sql"
	"maps"
	"net/http"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type scopeRoleOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Template     string `json:"templateIdentity,omitempty"`
	TemplateName string `json:"templateName,omitempty"`
}
type scopeOptions struct {
	UnavailableSelections []string                       `json:"unavailableSelections,omitempty"`
	Selections            map[string][]fleetTargetOption `json:"selections,omitempty"`
	Permissions           []string                       `json:"permissions"`
	Groups                []rbac.PermGroup               `json:"groups,omitempty"`
	ServerRoles           []scopeRoleOption              `json:"serverRoles"`
}

func (h *userHandler) scopeRoleOptions(w http.ResponseWriter, req *http.Request) {
	id, err := h.roleTarget(req)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	ctx := req.Context()
	actorID := auth.UserFromContext(ctx).ID
	verified, err := h.verifyCaller(ctx, actorID)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, actorID, verified)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if !actor.can(id, "scopeRoles:read") || !actor.can(id, "scopeRoles:edit") && !actor.can(id, "scopeRoles:create") {
		workloadError(w, req, errScopeDenied)
		return
	}
	options, err := transferableOptions(ctx, tx, actor, id)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if err := tx.Commit(); err != nil {
		workloadError(w, req, err)
		return
	}
	options.Selections = map[string][]fleetTargetOption{}
	for _, key := range options.Permissions {
		def, ok := rbac.LookupFleetPermission(key)
		if !ok || def.Selection.Kind == "" {
			continue
		}
		choices, err := h.fleetTargetOptions(ctx, id, []string{key})
		if apierrors.IsForbidden(err) {
			// A registration may read game templates but have no access to
			// destination Secrets. Writes still verify every selected UID.
			options.UnavailableSelections = append(options.UnavailableSelections, key)
			continue
		}
		if err != nil {
			workloadError(w, req, err)
			return
		}
		maps.Copy(options.Selections, choices)
	}
	// Only identify template installations already visible in this registration.
	templateNames := make(map[string]string)
	for _, target := range options.Selections["templates:use"] {
		templateNames["installation:"+id.RegistrationUID+"/"+target.ID] = target.Name
	}
	for i := range options.ServerRoles {
		options.ServerRoles[i].TemplateName = templateNames[options.ServerRoles[i].Template]
	}
	writeJSON(w, options)
}

func transferableOptions(ctx context.Context, tx *sql.Tx, actor scopeActor, id scope.WorkloadIdentity) (scopeOptions, error) {
	out := scopeOptions{Permissions: []string{}, ServerRoles: []scopeRoleOption{}}
	for _, p := range rbac.FleetCatalog() {
		if !rbac.ValidPermission(p.Key) || !rbac.WorkloadPermissionAllowed(p.Key, id.Namespace != "*") {
			continue
		}
		allowed, err := actor.canConvey(ctx, tx, id, workloadRole{Permissions: []string{p.Key}})
		if !allowed && err == nil && p.Key == "servers:security" {
			for _, field := range p.Selection.Fields {
				allowed, err = actor.canConvey(ctx, tx, id, workloadRole{Permissions: []string{p.Key}, Selections: map[string][]string{p.Key: {field}}})
				if err != nil || allowed {
					break
				}
			}
		}
		if err != nil {
			return out, err
		}
		if allowed {
			out.Permissions = append(out.Permissions, p.Key)
		}
	}
	for _, group := range rbac.EditorCatalog {
		visible := rbac.PermGroup{Resource: group.Resource, Label: group.Label}
		for _, perm := range group.Permissions {
			if slices.Contains(out.Permissions, perm.Key) {
				perm.Overlaps = slices.DeleteFunc(slices.Clone(perm.Overlaps), func(key string) bool {
					return !slices.Contains(out.Permissions, key)
				})
				visible.Permissions = append(visible.Permissions, perm)
			}
		}
		if len(visible.Permissions) > 0 {
			out.Groups = append(out.Groups, visible)
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,name,template_identity FROM server_access_roles WHERE retired=0 AND target_server_uid='' ORDER BY name,id")
	if err != nil {
		return out, err
	}
	var candidates []scopeRoleOption
	for rows.Next() {
		var role scopeRoleOption
		if err := rows.Scan(&role.ID, &role.Name, &role.Template); err != nil {
			_ = rows.Close()
			return out, err
		}
		candidates = append(candidates, role)
	}
	err = rows.Err()
	if closeErr := rows.Close(); closeErr != nil {
		return out, closeErr
	}
	if err != nil {
		return out, err
	}
	for _, role := range candidates {
		full, err := readInheritedRole(ctx, tx, role.ID)
		if err != nil {
			return out, err
		}
		allowed, err := actor.canConvey(ctx, tx, id, workloadRole{ServerRoles: []inheritedRole{full}})
		if err != nil {
			return out, err
		}
		if allowed {
			out.ServerRoles = append(out.ServerRoles, role)
		}
	}
	return out, nil
}

type scopeBindingRow struct {
	bindingDTO
	UserID   int64  `json:"userId"`
	Username string `json:"username"`
	Active   bool   `json:"active"`
}

func (h *userHandler) scopeBindings(w http.ResponseWriter, req *http.Request) {
	id, err := h.dutyTarget(req, "bindings:read")
	if err != nil {
		workloadError(w, req, err)
		return
	}
	ctx := req.Context()
	rows, err := h.db.DB.QueryContext(ctx, `SELECT u.id,u.username,b.role_name,b.cluster,b.namespace,b.registration_uid,b.namespace_uid
 FROM user_role_bindings b JOIN users u ON u.id=b.user_id WHERE b.binding_kind='workload' AND b.cluster=? AND (?='*' OR b.namespace=?)
 ORDER BY b.namespace,u.username,b.role_name`, id.Cluster, id.Namespace, id.Namespace)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	var candidates []scopeBindingRow
	var identities []auth.WorkloadGrants
	for rows.Next() {
		var row scopeBindingRow
		row.Kind = "workload"
		if err := rows.Scan(&row.UserID, &row.Username, &row.RoleName, &row.Cluster, &row.Namespace, &row.RegistrationUID, &row.NamespaceUID); err != nil {
			_ = rows.Close()
			workloadError(w, req, err)
			return
		}
		candidates = append(candidates, row)
		identities = append(identities, auth.WorkloadGrants{Scope: row.identity()})
	}
	err = rows.Err()
	if closeErr := rows.Close(); closeErr != nil {
		workloadError(w, req, closeErr)
		return
	}
	if err != nil {
		workloadError(w, req, err)
		return
	}
	resolver, _ := h.clusters.(scope.WorkloadResolver)
	verified := auth.VerifiedScopes(ctx, resolver, identities)
	actor := auth.UserFromContext(ctx)
	out := []scopeBindingRow{}
	for _, row := range candidates {
		row.Active = verified[row.identity()] && id.Covers(row.identity())
		if row.Active || actor.IsPrimaryAdmin() {
			out = append(out, row)
		}
	}
	writeJSON(w, out)
}
