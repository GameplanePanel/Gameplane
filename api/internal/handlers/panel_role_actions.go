package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func panelRoleReader(ctx context.Context, q db.Reader) (*auth.User, error) {
	role, err := auth.WorkloadCredentialRole(ctx, q)
	if errors.Is(err, auth.ErrCredentialSessionChanged) {
		return nil, errScopeDenied
	}
	if err != nil {
		return nil, fmt.Errorf("check panel role reader session: %w", err)
	}
	caller := auth.UserFromContext(ctx)
	perms, err := auth.LoadPrimaryPerms(ctx, q, caller.ID)
	if err != nil {
		return nil, fmt.Errorf("load panel role reader: %w", err)
	}
	actor := &auth.User{ID: caller.ID, Role: role, Perms: perms}
	if !panelCan(actor, "roles:read") || !panelCan(caller, "roles:read") {
		return nil, errScopeDenied
	}
	return actor, nil
}

// Verify each relevant placement once, outside the read transaction. The
// standalone registry can use this same SQLite connection. An assignment
// added later is checked in the snapshot and cannot manufacture a verified UID.
func (h *roleHandler) panelRoleScopes(req *http.Request) (map[scope.WorkloadIdentity]bool, error) {
	ctx := req.Context()
	caller := auth.UserFromContext(ctx)
	resolver, ok := h.clusters.(scope.WorkloadResolver)
	if !ok || req.Method != http.MethodGet || !isPanelSession(ctx) ||
		!panelCan(caller, "roles:read") || !panelCan(caller, "roles:manage", "roles:edit") {
		return nil, nil
	}
	rows, err := h.db.DB.QueryContext(ctx, `SELECT DISTINCT b.cluster,b.namespace,b.registration_uid,b.namespace_uid,b.user_id=?
		FROM user_role_bindings b WHERE b.binding_kind='workload' AND (b.user_id=? OR NOT EXISTS (
			SELECT 1 FROM workload_role_scopes s WHERE s.role_name=b.role_name))`, caller.ID, caller.ID)
	if err != nil {
		return nil, fmt.Errorf("list shared role scopes: %w", err)
	}
	var grants []auth.WorkloadGrants
	for rows.Next() {
		var id scope.WorkloadIdentity
		var own bool
		if err := rows.Scan(&id.Cluster, &id.Namespace, &id.RegistrationUID, &id.NamespaceUID, &own); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read shared role scope: %w", err)
		}
		if own || caller.Can("scopeRoles:edit", true, id.Cluster, id.Namespace) && caller.Can("scopeRoles:read", true, id.Cluster, id.Namespace) &&
			caller.Can("bindings:read", true, id.Cluster, id.Namespace) {
			grants = append(grants, auth.WorkloadGrants{Scope: id})
		}
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close shared role scopes: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate shared role scopes: %w", err)
	}
	return auth.VerifiedScopes(ctx, resolver, grants), ctx.Err()
}

// A shared definition changes every current assignee, including those holding
// a different primary role. Use the same ceiling for discovery and mutation.
func panelHoldersWithinCeiling(ctx context.Context, q db.Reader, actor *auth.User, name string) (bool, error) {
	if actor.IsPrimaryAdmin() {
		return true, nil
	}
	affected, err := roleColumn(ctx, q, `SELECT DISTINCT u.role FROM user_role_bindings active JOIN users u ON u.id=active.user_id
		JOIN user_role_bindings primary_binding ON primary_binding.user_id=u.id AND primary_binding.role_name=u.role
		AND primary_binding.binding_kind='primary' AND primary_binding.cluster='local' AND primary_binding.namespace='*'
		WHERE active.role_name=? AND active.binding_kind='workload' ORDER BY u.role`, name)
	if err != nil {
		return false, fmt.Errorf("list shared panel role holders: %w", err)
	}
	for _, role := range affected {
		if ok, err := panelRoleConveyable(ctx, q, role, actor); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

type panelRoleUsage struct {
	assigned, shared bool
}

type panelRoleActions struct {
	verified     map[scope.WorkloadIdentity]bool
	providers    map[string]string
	edit, remove bool
}

func (a panelRoleActions) project(req *http.Request, tx *sql.Tx, actor *auth.User, role *roleDTO, used panelRoleUsage) error {
	editable, deletable := false, false
	role.Editable, role.Deletable = &editable, &deletable
	if role.Transferable == nil || !*role.Transferable {
		return nil
	}
	_, reserved := a.providers[role.Name]
	deletable = a.remove && !role.Builtin && !used.assigned && !reserved
	editable = a.edit && (!role.Builtin || role.Name != rbac.RoleAdmin && role.Name != assignedServersOnly && panelCan(actor, "roles:manage"))
	if !editable || !used.shared {
		return nil
	}
	ok, err := panelHoldersWithinCeiling(req.Context(), tx, actor, role.Name)
	if err != nil || !ok {
		editable = false
		return err
	}
	err = sharedEditAllowed(req, tx, role.Name, roleUpdateReq{}, a.verified, a.verified)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errScopeDenied), errors.Is(err, errScopeEligibility), errors.Is(err, errScopeRoleMissing), errors.Is(err, db.ErrPendingAccessReview):
		editable = false
		return nil
	default:
		return fmt.Errorf("check shared panel role editing: %w", err)
	}
}
