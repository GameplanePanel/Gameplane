package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type scopeRoleOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Revision     int64  `json:"revision"`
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
	tx, err := h.db.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		workloadError(w, req, fmt.Errorf("begin scope role options: %w", err))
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
		workloadError(w, req, fmt.Errorf("finish scope role options: %w", err))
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
	rows, err := tx.QueryContext(ctx, "SELECT id,name,template_identity,revision FROM server_access_roles WHERE retired=0 AND target_server_uid='' ORDER BY name,id")
	if err != nil {
		return out, fmt.Errorf("read shared server roles: %w", err)
	}
	var candidates []scopeRoleOption
	for rows.Next() {
		var role scopeRoleOption
		if err := rows.Scan(&role.ID, &role.Name, &role.Template, &role.Revision); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("scan shared server role: %w", err)
		}
		candidates = append(candidates, role)
	}
	err = rows.Err()
	if closeErr := rows.Close(); closeErr != nil {
		return out, fmt.Errorf("close shared server roles: %w", closeErr)
	}
	if err != nil {
		return out, fmt.Errorf("iterate shared server roles: %w", err)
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
	bindingCapabilities
	UserID   int64  `json:"userId"`
	Username string `json:"username"`
	Active   bool   `json:"active"`
}

func readScopeBindings(ctx context.Context, q db.Reader, id scope.WorkloadIdentity, subject int64) ([]scopeBindingRow, error) {
	query := `SELECT u.id,u.username,b.role_name,b.cluster,b.namespace,b.registration_uid,b.namespace_uid
		FROM user_role_bindings b JOIN users u ON u.id=b.user_id WHERE b.binding_kind='workload'`
	var args []any
	switch {
	case subject > 0:
		query += " AND b.user_id=?"
		args = []any{subject}
	case id.Verified():
		query += " AND b.cluster=? AND (?='*' OR b.namespace=?)"
		args = []any{id.Cluster, id.Namespace, id.Namespace}
	default:
		return nil, errScopeDenied
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY b.cluster,b.namespace,u.username,b.role_name", args...)
	if err != nil {
		return nil, fmt.Errorf("read workload bindings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var candidates []scopeBindingRow
	for rows.Next() {
		var row scopeBindingRow
		row.Kind = "workload"
		if err := rows.Scan(&row.UserID, &row.Username, &row.RoleName, &row.Cluster, &row.Namespace, &row.RegistrationUID, &row.NamespaceUID); err != nil {
			return nil, fmt.Errorf("scan workload binding: %w", err)
		}
		candidates = append(candidates, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate workload bindings: %w", err)
	}
	return candidates, nil
}

func (h *userHandler) scopeBindings(w http.ResponseWriter, req *http.Request) {
	id, err := h.dutyTarget(req, "bindings:read")
	if err != nil {
		workloadError(w, req, err)
		return
	}
	ctx := req.Context()
	candidates, err := readScopeBindings(ctx, h.db.DB, id, 0)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	resolver, _ := h.clusters.(scope.WorkloadResolver)
	live := bindingTargets(ctx, resolver, candidates)
	caller := auth.UserFromContext(ctx)
	verified, err := h.verifyCaller(ctx, caller.ID)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	tx, err := h.db.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		workloadError(w, req, fmt.Errorf("begin scope bindings list: %w", err))
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, caller.ID, verified)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if !actor.can(id, "bindings:read") {
		workloadError(w, req, errScopeDenied)
		return
	}
	candidates, err = readScopeBindings(ctx, tx, id, 0)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	out := []scopeBindingRow{}
	for _, row := range candidates {
		current := live[row.identity()]
		row.Active = current == row.identity() && id.Covers(current)
		if !row.Active && !actor.user.IsPrimaryAdmin() {
			continue
		}
		if id.Covers(current) {
			row.bindingCapabilities, err = actor.bindingActions(ctx, tx, row.UserID, row.bindingDTO, current)
			if err != nil {
				workloadError(w, req, err)
				return
			}
		}
		out = append(out, row)
	}
	writeJSON(w, out)
}
