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
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate role entries: %w", err)
	}
	return items, nil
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
	user      *auth.User
	grants    []auth.WorkloadGrants
	verified  map[scope.WorkloadIdentity]bool
	templates *access.ScopeTemplates
}

func currentScopeActor(ctx context.Context, tx *sql.Tx, id int64, verified map[scope.WorkloadIdentity]bool) (scopeActor, error) {
	caller := auth.UserFromContext(ctx)
	if caller == nil || caller.ID != id {
		return scopeActor{}, errScopeDenied
	}
	role, err := auth.WorkloadCredentialRole(ctx, tx)
	if errors.Is(err, auth.ErrCredentialSessionChanged) {
		return scopeActor{}, errScopeDenied
	}
	if err != nil {
		return scopeActor{}, fmt.Errorf("check workload credential: %w", err)
	}
	perms, err := auth.LoadPrimaryPerms(ctx, tx, id)
	if err != nil {
		return scopeActor{}, err
	}
	grants, err := auth.ReadWorkloadGrants(ctx, tx, id)
	if err != nil {
		return scopeActor{}, err
	}
	// Keep workload UIDs alongside their rights. Flattening them into the
	// primary map by name could apply a verified grant to a replacement
	// discovered by another lookup in the same request.
	return scopeActor{user: &auth.User{ID: id, Role: role, Perms: perms}, grants: grants, verified: verified, templates: &access.ScopeTemplates{}}, nil
}

func (a scopeActor) can(target scope.WorkloadIdentity, key string) bool {
	if a.user.Can(key, true, target.Cluster, target.Namespace) {
		return true
	}
	for _, grant := range a.grants {
		if a.verified[grant.Scope] && grant.Scope.Covers(target) && rbac.WorkloadPermissionAllowed(key, grant.Scope.Namespace != "*") && slices.Contains(grant.Permissions, key) {
			return true
		}
	}
	return false
}

func (a scopeActor) mayBind(target scope.WorkloadIdentity, verb string) bool {
	return a.can(target, "bindings:read") && a.can(target, "scopeRoles:read") &&
		(a.can(target, verb) || a.user.Can("users:manage", false, "", ""))
}

// An indirect change through a live role must observe the same protected
// account and pending-review boundary as changing the binding itself.
func (a scopeActor) checkRecipient(ctx context.Context, tx *sql.Tx, subject int64, id scope.WorkloadIdentity) error {
	if !a.user.IsPrimaryAdmin() {
		if a.user.ID == subject {
			return errScopeDenied
		}
		protected, err := userIsPrivileged(ctx, tx, subject)
		if err != nil {
			return fmt.Errorf("check workload recipient: %w", err)
		}
		if protected {
			return errScopeDenied
		}
	}
	return db.CheckScopeAssignmentGuards(ctx, tx, a.user.ID, subject, id.Cluster, id.Namespace, id.RegistrationUID, id.NamespaceUID, a.user.IsPrimaryAdmin())
}

func (a scopeActor) checkAssignees(ctx context.Context, tx *sql.Tx, target scope.WorkloadIdentity, checked map[scope.WorkloadIdentity]bool, assignments []scopeAssignee) error {
	for _, assigned := range assignments {
		id := assigned.Scope
		if !checked[id] || !target.Covers(id) || !a.can(id, "scopeRoles:edit") || !a.can(id, "bindings:read") {
			return errScopeDenied
		}
		if err := a.checkRecipient(ctx, tx, assigned.UserID, id); err != nil {
			return fmt.Errorf("check scope role assignee: %w", err)
		}
	}
	return nil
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
	var available []inheritedRole
	if len(proposed.ServerRoles) > 0 {
		roles, err := a.inheritedRights(ctx, tx, target)
		if err != nil {
			return false, err
		}
		available = roles
	}
	var effects []serveraccess.Grant
	for _, inherited := range proposed.ServerRoles {
		grants, complete, err := a.templates.Expand(ctx, tx, inherited.ID, inherited.Grants)
		if err != nil || !complete {
			return false, err
		}
		inherited.Grants = grants
		if !canConveyServerRole(available, inherited) {
			return false, nil
		}
		effects = append(effects, grants...)
		for _, grant := range grants {
			checks, verified, err := a.templates.EffectChecks(ctx, tx, grant)
			if err != nil || !verified {
				return false, err
			}
			if !coversPrerequisites(available, inherited, grant, checks) {
				return false, nil
			}
			effects = append(effects, checks...)
		}
	}
	blocked, err := access.ScopeBlocks(ctx, tx, a.user.ID, target, effects, proposed.Permissions...)
	return len(blocked) == 0 && err == nil, err
}

func (a scopeActor) inheritedRights(ctx context.Context, tx *sql.Tx, target scope.WorkloadIdentity) ([]inheritedRole, error) {
	var available []inheritedRole
	for _, g := range a.grants {
		if !a.verified[g.Scope] || !g.Scope.Covers(target) {
			continue
		}
		r, err := readWorkloadRole(ctx, tx, g.Role)
		if err != nil {
			return nil, err
		}
		for _, role := range r.ServerRoles {
			grants, complete, err := a.templates.Expand(ctx, tx, role.ID, role.Grants)
			if err != nil {
				return nil, fmt.Errorf("expand delegate server rights: %w", err)
			}
			if complete {
				role.Grants = grants
				available = append(available, role)
			}
		}
	}
	return available, nil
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
	if serveraccess.IsBaseRole(want.ID) && !slices.ContainsFunc(available, func(r inheritedRole) bool { return r.ID == want.ID }) {
		// Other roles do not track future additions to this permanent base.
		return false
	}
	if want.Template != "" && len(want.Grants) == 0 {
		return false
	}
	for _, grant := range want.Grants {
		switch grant.Action {
		case "members.invite", "members.edit", "members.remove":
			// Ownership of one current server cannot authorize forwarding
			// member management across the scope's future servers.
			return false
		}
		views, err := access.GrantViews(grant)
		if err != nil || !coversInheritedGrant(available, want.ID, grant, "", false) {
			return false
		}
		if !coversPrerequisites(available, want, grant, views) {
			return false
		}
	}
	return true
}

func coversPrerequisites(available []inheritedRole, want inheritedRole, grant serveraccess.Grant, required []serveraccess.Grant) bool {
	origin := want.Template
	if ref := grant.TemplatePermission; ref != nil {
		origin = ref.Template
	}
	for _, check := range required {
		if !coversInheritedGrant(available, want.ID, check, origin, true) {
			return false
		}
	}
	return true
}

func coversInheritedGrant(available []inheritedRole, roleID string, grant serveraccess.Grant, origin string, prerequisite bool) bool {
	action, ok := serveraccess.Lookup(grant.Action)
	if !ok {
		return false
	}
	selectors := grant.Selectors
	if action.SelectorKind == serveraccess.NoSelector {
		selectors = []serveraccess.Selector{{}}
	}
	for _, selector := range selectors {
		covered := slices.ContainsFunc(available, func(role inheritedRole) bool {
			if role.Template != "" && role.ID != roleID {
				// A same-origin but different optional role may be absent
				// on a future installation.
				return false
			}
			return slices.ContainsFunc(role.Grants, func(have serveraccess.Grant) bool {
				if have.Action != grant.Action {
					return false
				}
				want := selector
				if ref := have.TemplatePermission; ref != nil {
					if prerequisite && origin == ref.Template {
						// The required view may have its own reviewed ID.
						if want.Template == origin {
							want.Definition = ref.Definition
						}
					} else if grant.TemplatePermission == nil || *grant.TemplatePermission != *ref {
						// Conditional authority cannot supply an independent grant.
						return false
					}
				} else if grant.TemplatePermission != nil && (grant.Action == "actions.run" || grant.Action == "metrics.view") {
					// An unqualified selector cannot authorize a reviewed
					// command or metric on future installations.
					return false
				}
				return have.Covers(want)
			})
		})
		if !covered {
			return false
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
