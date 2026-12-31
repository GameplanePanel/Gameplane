package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func (h *userHandler) mountScopeRoles(r chi.Router) {
	r.Get("/scope-bindings", h.scopeBindings)
	r.Get("/scope-audit", h.scopeAudit)
	r.Route("/scope-roles", func(r chi.Router) {
		r.Get("/", h.listScopeRoles)
		r.Get("/options", h.scopeRoleOptions)
		r.Post("/preview", func(w http.ResponseWriter, req *http.Request) { h.changeScopeRole(w, req, true) })
		r.Post("/", func(w http.ResponseWriter, req *http.Request) { h.changeScopeRole(w, req, false) })
		r.Put("/{role}", func(w http.ResponseWriter, req *http.Request) { h.changeScopeRole(w, req, false) })
		r.Delete("/{role}", func(w http.ResponseWriter, req *http.Request) { h.changeScopeRole(w, req, false) })
	})
}

func (h *userHandler) roleTarget(req *http.Request) (scope.WorkloadIdentity, error) {
	return h.dutyTarget(req, "scopeRoles:read")
}

func (h *userHandler) dutyTarget(req *http.Request, key string) (scope.WorkloadIdentity, error) {
	namespace := req.URL.Query().Get("namespace")
	if namespace == "" {
		namespace = "*"
	}
	cluster := scope.RequestedCluster(req)
	u := auth.UserFromContext(req.Context())
	if u == nil || !u.Can(key, true, cluster, namespace) {
		return scope.WorkloadIdentity{}, errScopeDenied
	}
	resolver, ok := h.clusters.(scope.WorkloadResolver)
	if !ok {
		return scope.WorkloadIdentity{}, errScopeChanged
	}
	return resolveReviewedScope(req.Context(), resolver, cluster, namespace)
}

func (h *userHandler) listScopeRoles(w http.ResponseWriter, req *http.Request) {
	id, err := h.roleTarget(req)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	roles, err := h.scopeRoleProjections(req.Context(), id)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	writeJSON(w, roles)
}

type scopeRoleRequest struct {
	Name          string               `json:"name"`
	Description   *string              `json:"description"`
	Permissions   *[]string            `json:"permissions"`
	Selections    *map[string][]string `json:"selections"`
	ServerRoleIDs *[]string            `json:"serverRoleIds"`
	Operation     string               `json:"operation"`
	Preview       string               `json:"preview"`
}

type scopeRoleChange struct {
	scopeImpact
	Actor       int64                  `json:"actorId"`
	Scope       scope.WorkloadIdentity `json:"scope"`
	Before      *workloadRole          `json:"before,omitempty"`
	After       *workloadRole          `json:"after,omitempty"`
	Assignments int                    `json:"assignments"`
	Assignees   []reviewedAssignee     `json:"assignees,omitempty"`
	Revision    int64                  `json:"revision"`
	Preview     string                 `json:"preview"`
}

// The preview can show only assignments checked for bindings:read. Keep
// the wire projection separate from the stored audit and receipt format.
type reviewedAssignee struct {
	UserID int64                  `json:"userId"`
	Scope  scope.WorkloadIdentity `json:"scope"`
}

type scopeAssignee struct {
	UserID int64
	Scope  scope.WorkloadIdentity
}

func scopeAssignees(ctx context.Context, q db.Reader, name string) ([]scopeAssignee, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id,cluster,namespace,registration_uid,namespace_uid FROM user_role_bindings
		WHERE role_name=? AND binding_kind='workload' ORDER BY user_id, cluster, namespace`, name)
	if err != nil {
		return nil, fmt.Errorf("inspect scope role assignments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []scopeAssignee
	for rows.Next() {
		var assigned scopeAssignee
		s := &assigned.Scope
		if err := rows.Scan(&assigned.UserID, &s.Cluster, &s.Namespace, &s.RegistrationUID, &s.NamespaceUID); err != nil {
			return nil, fmt.Errorf("scan scope role assignment: %w", err)
		}
		out = append(out, assigned)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scoped assignments: %w", err)
	}
	return out, nil
}

func (h *userHandler) changeScopeRole(w http.ResponseWriter, req *http.Request, previewOnly bool) {
	scopeID, err := h.roleTarget(req)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	var body scopeRoleRequest
	if req.Method != http.MethodDelete {
		if !decodeAccessRequest(w, req, &body) {
			return
		}
	} else {
		body.Preview = req.URL.Query().Get("preview")
	}
	if !previewOnly {
		var operation string
		switch req.Method {
		case http.MethodPost:
			operation = "create"
		case http.MethodPut:
			operation = "edit"
		case http.MethodDelete:
			operation = "delete"
		}
		if body.Operation != "" && body.Operation != operation {
			httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
			return
		}
		body.Operation = operation
	}
	if name := chi.URLParam(req, "role"); name != "" {
		if body.Name != "" && body.Name != name {
			httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
			return
		}
		body.Name = name
	}
	if !identifierRE.MatchString(body.Name) || !slices.Contains([]string{"create", "edit", "delete"}, body.Operation) {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	ctx := req.Context()
	u := auth.UserFromContext(ctx)
	if !u.Can("scopeRoles:"+body.Operation, true, scopeID.Cluster, scopeID.Namespace) {
		workloadError(w, req, errScopeDenied)
		return
	}
	verified, err := h.verifyCaller(ctx, u.ID)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	assignees, err := scopeAssignees(ctx, h.db.DB, body.Name)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if body.Selections != nil {
		if err := h.verifyFleetChoices(ctx, scopeID, *body.Selections); err != nil {
			workloadError(w, req, err)
			return
		}
	}
	toVerify := make([]auth.WorkloadGrants, 0, len(assignees))
	for _, a := range assignees {
		toVerify = append(toVerify, auth.WorkloadGrants{Scope: a.Scope})
	}
	resolver, _ := h.clusters.(scope.WorkloadResolver)
	checked := auth.VerifiedScopes(ctx, resolver, toVerify)
	inventory := inspectScope(ctx, scopeID)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, u.ID, verified)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if !actor.can(scopeID, "scopeRoles:"+body.Operation) || !actor.can(scopeID, "scopeRoles:read") {
		workloadError(w, req, errScopeDenied)
		return
	}
	assignments, err := scopeAssignees(ctx, tx, body.Name)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	change, err := prepareScopeRole(ctx, tx, actor, scopeID, body, checked, assignments)
	proposal := change
	if err == nil {
		change.scopeImpact, err = applyScopePreview(ctx, tx, actor, inventory, change.Before, change.After, assignments, previewOnly, change.apply)
	}
	if err == nil {
		change.Preview, err = scopeReview(ctx, tx, actor.user.ID, []any{"role", proposal, assignments}, inventory, change.scopeImpact, previewOnly, body.Preview)
	}
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if previewOnly {
		for _, assigned := range assignments {
			change.Assignees = append(change.Assignees, reviewedAssignee(assigned))
		}
		writeJSON(w, change)
		return
	}
	status := http.StatusOK
	if change.Before == nil {
		status = http.StatusCreated
	} else if change.After == nil {
		status = http.StatusNoContent
	}
	op := "scopeRoles:" + body.Operation
	audit.Attribute(ctx, scopeID, op, body.Name)
	if err := commitPolicyChange(req, tx, h.auditor, actor.user, body.Name, status, op, change.Preview, map[string]any{
		"scope": scopeID, "before": change.Before, "after": change.After, "assignments": assignments,
		"targets": change.auditTargets, "partial": inventory.partial, "future": change.Future,
	}); err != nil {
		workloadError(w, req, err)
		return
	}
	if change.After == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if change.Before == nil {
		writeJSONCreated(w, change.After)
		return
	}
	writeJSON(w, change.After)
}

func prepareScopeRole(ctx context.Context, tx *sql.Tx, actor scopeActor, id scope.WorkloadIdentity, req scopeRoleRequest, checked map[scope.WorkloadIdentity]bool, assignments []scopeAssignee) (scopeRoleChange, error) {
	change := scopeRoleChange{Scope: id, Actor: actor.user.ID}
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&change.Revision); err != nil {
		return change, fmt.Errorf("load active policy: %w", err)
	}
	current, err := readWorkloadRole(ctx, tx, req.Name)
	next := workloadRole{Name: req.Name, Declared: &id, Permissions: []string{}, ServerRoles: []inheritedRole{}}
	if req.Operation == "create" {
		if err == nil {
			return change, errScopeChanged
		}
		if !errors.Is(err, errScopeRoleMissing) {
			return change, err
		}
		if err := checkNewRoleReferences(ctx, tx, req.Name); err != nil {
			return change, err
		}
	} else {
		if err != nil {
			return change, err
		}
		// A declaration on a replaced target grants nothing, so the primary admin may remove it.
		orphaned := req.Operation == "delete" && actor.user.IsPrimaryAdmin() && current.Declared != nil && *current.Declared != id &&
			current.Declared.Cluster == id.Cluster && current.Declared.Namespace == id.Namespace
		if !orphaned {
			if current.Declared == nil || *current.Declared != id {
				return change, errScopeDenied
			}
			if can, err := actor.canConvey(ctx, tx, id, current); err != nil {
				return change, err
			} else if !can {
				return change, errScopeDenied
			}
		}
		change.Before = &current
		next = current
	}
	if req.Operation != "delete" {
		if req.Description != nil {
			next.Description = *req.Description
		}
		if req.Permissions != nil {
			next.Permissions = dedupSorted(*req.Permissions)
		}
		if req.Selections != nil {
			next.Selections = *req.Selections
		}
		if err := validateWorkloadSelections(next); err != nil {
			return change, err
		}
		if req.ServerRoleIDs != nil {
			next.ServerRoles = []inheritedRole{}
			for _, name := range dedupSorted(*req.ServerRoleIDs) {
				r, err := readInheritedRole(ctx, tx, name)
				if err != nil {
					return change, err
				}
				if r.Retired && !slices.ContainsFunc(current.ServerRoles, func(p inheritedRole) bool { return p.ID == r.ID }) {
					return change, errScopeRoleMissing
				}
				next.ServerRoles = append(next.ServerRoles, r)
			}
		}
		if ok, err := actor.canConvey(ctx, tx, id, next); err != nil {
			return change, err
		} else if !ok {
			return change, errScopeDenied
		}
		change.After = &next
	}
	change.Assignments = len(assignments)
	if req.Operation == "delete" {
		used, err := assignedRole(ctx, tx, req.Name)
		if err != nil {
			return change, err
		}
		if used {
			return change, errScopeChanged
		}
	}
	if err := actor.checkAssignees(ctx, tx, id, checked, assignments); err != nil {
		return change, err
	}
	return change, nil
}

func (c scopeRoleChange) apply(ctx context.Context, tx *sql.Tx) error {
	if c.Before == nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO roles(name,description,builtin) VALUES(?,?,0)", c.After.Name, c.After.Description); err != nil {
			return fmt.Errorf("create scoped role: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO workload_role_scopes(role_name,cluster,namespace,registration_uid,namespace_uid) VALUES(?,?,?,?,?)`,
			c.After.Name, c.Scope.Cluster, c.Scope.Namespace, c.Scope.RegistrationUID, c.Scope.NamespaceUID); err != nil {
			return fmt.Errorf("declare role scope: %w", err)
		}
	} else {
		for _, query := range []string{"DELETE FROM workload_role_inheritance WHERE role_name=?", "DELETE FROM role_permissions WHERE role_name=?"} {
			if _, err := tx.ExecContext(ctx, query, c.Before.Name); err != nil {
				return fmt.Errorf("clear role contents: %w", err)
			}
		}
	}
	if c.After != nil {
		if _, err := tx.ExecContext(ctx, "UPDATE roles SET description=?,updated_at=? WHERE name=?", c.After.Description, db.NowTimestamp(), c.After.Name); err != nil {
			return fmt.Errorf("update scope role: %w", err)
		}
		for _, p := range c.After.Permissions {
			if _, err := tx.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES(?,?)", c.After.Name, p); err != nil {
				return fmt.Errorf("insert workload permission: %w", err)
			}
		}
		for _, r := range c.After.ServerRoles {
			if _, err := tx.ExecContext(ctx, "INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES(?,?)", c.After.Name, r.ID); err != nil {
				return fmt.Errorf("select inherited role: %w", err)
			}
		}
		if err := saveRoleSelections(ctx, tx, c.After.Name, c.After.Selections); err != nil {
			return err
		}
	} else {
		if err := saveRoleSelections(ctx, tx, c.Before.Name, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM workload_role_scopes WHERE role_name=?", c.Before.Name); err != nil {
			return fmt.Errorf("delete declared scope: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM roles WHERE name=?", c.Before.Name); err != nil {
			return fmt.Errorf("delete scope role: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
		return fmt.Errorf("advance scope policy revision: %w", err)
	}
	return nil
}
