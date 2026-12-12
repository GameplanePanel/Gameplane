package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

var errScopeDenied = errors.New("workload authorization denied")
var errScopeEligibility = errors.New("role contains permissions unavailable at this workload scope")
var errPrimaryBinding = errors.New("the primary panel binding is managed through the primary role")
var errScopeChanged = errors.New("workload scope or policy changed; refresh the impact preview")
var errScopeRoleMissing = errors.New("workload role is unavailable")

type inheritedRole struct {
	ID       string               `json:"id"`
	Name     string               `json:"name"`
	Template string               `json:"templateIdentity,omitempty"`
	Revision int64                `json:"revision"`
	Retired  bool                 `json:"retired"`
	Grants   []serveraccess.Grant `json:"grants"`
}

type workloadRole struct {
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Declared    *scope.WorkloadIdentity `json:"scope,omitempty"`
	Permissions []string                `json:"permissions"`
	Selections  map[string][]string     `json:"selections,omitempty"`
	ServerRoles []inheritedRole         `json:"serverRoles"`
}

func readInheritedRole(ctx context.Context, q db.Reader, id string) (inheritedRole, error) {
	var r inheritedRole
	var raw string
	var retired int
	err := q.QueryRowContext(ctx, `SELECT id,name,template_identity,revision,retired,grants
		FROM server_access_roles WHERE id=? AND target_server_uid=''`, id).Scan(&r.ID, &r.Name, &r.Template, &r.Revision, &retired, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errScopeRoleMissing
	}
	if err != nil {
		return r, fmt.Errorf("read server role: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &r.Grants); err != nil {
		return r, fmt.Errorf("decode server role: %w", err)
	}
	r.Retired = retired != 0
	return r, nil
}

func roleColumn(ctx context.Context, q db.Reader, query, name string) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, name)
	if err != nil {
		return nil, fmt.Errorf("read role entries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan role entry: %w", err)
		}
		items = append(items, v)
	}
	return items, rows.Err()
}

func readWorkloadRole(ctx context.Context, q db.Reader, name string) (workloadRole, error) {
	r := workloadRole{Name: name, ServerRoles: []inheritedRole{}}
	var declared scope.WorkloadIdentity
	err := q.QueryRowContext(ctx, `SELECT r.description,COALESCE(s.cluster,''),COALESCE(s.namespace,''),
		 COALESCE(s.registration_uid,''),COALESCE(s.namespace_uid,'') FROM roles r
		 LEFT JOIN workload_role_scopes s ON s.role_name=r.name WHERE r.name=?`, name).
		Scan(&r.Description, &declared.Cluster, &declared.Namespace, &declared.RegistrationUID, &declared.NamespaceUID)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errScopeRoleMissing
	}
	if err != nil {
		return r, fmt.Errorf("read scope role: %w", err)
	}
	if declared.Cluster != "" {
		r.Declared = &declared
	}
	r.Permissions, err = roleColumn(ctx, q, "SELECT permission FROM role_permissions WHERE role_name=? ORDER BY permission", name)
	if err != nil {
		return r, err
	}
	r.Selections, err = readTargetSelections(ctx, q, name)
	if err != nil {
		return r, err
	}
	ids, err := roleColumn(ctx, q, "SELECT server_role_id FROM workload_role_inheritance WHERE role_name=? ORDER BY server_role_id", name)
	if err != nil {
		return r, err
	}
	for _, id := range ids {
		item, err := readInheritedRole(ctx, q, id)
		if err != nil {
			return r, err
		}
		r.ServerRoles = append(r.ServerRoles, item)
	}
	return r, nil
}

func (r workloadRole) eligible(target scope.WorkloadIdentity) bool {
	if !target.Verified() || r.Declared != nil && !r.Declared.Covers(target) {
		return false
	}
	return workloadPermissionsAllowed(r.Permissions, target.Namespace != "*")
}

func (r workloadRole) assignable(target scope.WorkloadIdentity) bool {
	// The reserved primary account role is not a workload grant. An old
	// supplemental binding can still be reviewed and removed using eligible.
	return r.Name != assignedServersOnly && r.eligible(target)
}

// Verify Kubernetes identities before the SQL transaction, then reread live
// role definitions and binding rows inside it. This order also works when
// the standalone registration backend uses the panel's single SQLite connection.
func (h *userHandler) verifyCaller(ctx context.Context, actorID int64) (map[scope.WorkloadIdentity]bool, error) {
	grants, err := auth.ReadWorkloadGrants(ctx, h.db.DB, actorID)
	if err != nil {
		return nil, err
	}
	resolver, _ := h.clusters.(scope.WorkloadResolver)
	return auth.VerifiedScopes(ctx, resolver, grants), ctx.Err()
}

type scopeActor struct {
	user     *auth.User
	grants   []auth.WorkloadGrants
	verified map[scope.WorkloadIdentity]bool
}

func currentScopeActor(ctx context.Context, tx *sql.Tx, id int64, verified map[scope.WorkloadIdentity]bool) (scopeActor, error) {
	perms, err := auth.LoadPrimaryPerms(ctx, tx, id)
	if err != nil {
		return scopeActor{}, err
	}
	grants, err := auth.ReadWorkloadGrants(ctx, tx, id)
	if err != nil {
		return scopeActor{}, err
	}
	auth.AddWorkloadPerms(perms, grants, verified, rbac.WorkloadPermissionAllowed)
	return scopeActor{user: &auth.User{ID: id, Perms: perms}, grants: grants, verified: verified}, nil
}

func (a scopeActor) can(target scope.WorkloadIdentity, key string) bool {
	return a.user.Can(key, true, target.Cluster, target.Namespace)
}

func (a scopeActor) mayBind(target scope.WorkloadIdentity, verb string) bool {
	bindView := a.can(target, "bindings:read") || a.user.Can("users:read", false, "", "")
	roleView := a.can(target, "scopeRoles:read") || a.user.Can("roles:read", false, "", "")
	return bindView && roleView && (a.can(target, verb) || a.user.Can("users:manage", false, "", ""))
}

func (a scopeActor) canConvey(ctx context.Context, tx *sql.Tx, target scope.WorkloadIdentity, proposed workloadRole) (bool, error) {
	if !proposed.eligible(target) {
		return false, nil
	}
	if a.user.IsPrimaryAdmin() {
		return true, nil
	}
	for _, p := range proposed.Permissions {
		if delegatesWorkloadAccess(p) || !a.can(target, p) {
			return false, nil
		}
		values := proposed.Selections[p]
		if p == "servers:security" && len(values) == 0 {
			def, _ := rbac.LookupFleetPermission(p)
			values = def.Selection.Fields
		}
		if len(values) > 0 {
			allowed, err := auth.SelectedFleetTargets(ctx, tx, a.user.ID, target, p)
			if err != nil {
				return false, err
			}
			for _, value := range values {
				if !allowed[value] {
					return false, nil
				}
			}
		}
	}
	var effects []serveraccess.Grant
	for _, inherited := range proposed.ServerRoles {
		effects = append(effects, inherited.Grants...)
	}
	blocked, err := access.ScopeBlocks(ctx, tx, a.user.ID, target, effects, proposed.Permissions...)
	if err != nil {
		return false, err
	}
	if len(blocked) > 0 {
		return false, nil
	}
	if len(proposed.ServerRoles) == 0 {
		return true, nil
	}
	var available []inheritedRole
	for _, g := range a.grants {
		if !a.verified[g.Scope] || !g.Scope.Covers(target) {
			continue
		}
		r, err := readWorkloadRole(ctx, tx, g.Role)
		if err != nil {
			return false, err
		}
		available = append(available, r.ServerRoles...)
	}
	for _, role := range proposed.ServerRoles {
		if !canConveyServerRole(available, role) {
			return false, nil
		}
	}
	return true, nil
}

// Delegation can only originate with the primary administrator. A scope
// delegate may pass on read access to policy, but no power to change it.
func delegatesWorkloadAccess(key string) bool {
	switch key {
	case "bindings:assign", "bindings:revoke", "scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete":
		return true
	}
	return false
}

func canConveyServerRole(available []inheritedRole, want inheritedRole) bool {
	for _, grant := range want.Grants {
		switch grant.Action {
		case "members.invite", "members.edit", "members.remove":
			// Ownership of one current server cannot authorize forwarding
			// member management across the scope's future servers.
			return false
		}
	}
	// Holding the same live base includes its approved per-template additions.
	for _, have := range available {
		if have.ID == want.ID {
			return true
		}
	}
	if serveraccess.IsBaseRole(want.ID) {
		// Other roles do not track future additions to this permanent base.
		return false
	}
	for _, grant := range want.Grants {
		action, ok := serveraccess.Lookup(grant.Action)
		if !ok || serveraccess.ValidateGrant(grant) != nil {
			return false
		}
		selectors := grant.Selectors
		if action.SelectorKind == serveraccess.NoSelector {
			selectors = []serveraccess.Selector{{}}
		}
		for _, selector := range selectors {
			if !slices.ContainsFunc(available, func(role inheritedRole) bool {
				return (role.Template == "" || role.Template == want.Template) &&
					slices.ContainsFunc(role.Grants, func(have serveraccess.Grant) bool {
						// A template-local permission may stop matching when its
						// approved mapping changes. It cannot supply an independent
						// grant, including actions with no selector of their own.
						if ref := have.TemplatePermission; ref != nil && (grant.TemplatePermission == nil || *grant.TemplatePermission != *ref) {
							return false
						}
						return have.Action == grant.Action && have.Covers(selector)
					})
			}) {
				return false
			}
		}
	}
	return true
}

func workloadError(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, errWorkloadUnreachable):
		writeUnreachableScope(w, req)
	case errors.Is(err, errScopeDenied), errors.Is(err, db.ErrPendingAccessReview):
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
	case errors.Is(err, errScopeChanged):
		httperr.WriteCode(w, req, http.StatusConflict, errScopeChanged)
	case errors.Is(err, errScopeRoleMissing):
		httperr.WriteCode(w, req, http.StatusNotFound, errScopeRoleMissing)
	case errors.Is(err, errScopeEligibility), errors.Is(err, errPrimaryBinding):
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
	default:
		httperr.Write(w, req, err)
	}
}
