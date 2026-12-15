package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountRoles wires the role-management surface: the permission catalog
// plus CRUD over custom roles. Writes require role visibility and the corresponding authoring duty.
func MountRoles(r chi.Router, store *db.Store) {
	MountRolesWithHelm(r, store, nil)
}

// MountRolesWithHelm is MountRoles for an install with a Helm-configured OIDC
// provider: helmPolicy is the policy loaded at startup, so deleting a role the
// Helm rules or fallback name is refused (spec 034). nil means no Helm provider.
func MountRolesWithHelm(r chi.Router, store *db.Store, helmPolicy *auth.ProviderPolicy, workloads ...scope.ClusterLister) {
	var clusters scope.ClusterLister
	if len(workloads) > 0 {
		clusters = workloads[0]
	}
	MountAuditedRoles(r, store, helmPolicy, clusters, audit.New(store))
}

// MountAuditedRoles connects role definition changes to the configured audit sinks.
func MountAuditedRoles(r chi.Router, store *db.Store, helmPolicy *auth.ProviderPolicy, clusters scope.ClusterLister, auditor *audit.Auditor) {
	h := &roleHandler{db: store, helmPolicy: helmPolicy, clusters: clusters, auditor: auditor}
	r.Route("/roles", func(r chi.Router) {
		r.Get("/", h.list)
		// Register the literal path before the {name} param so it isn't
		// captured as a role named "permissions".
		r.Get("/permissions", h.catalog)
		r.Get("/permissions/options", h.selectionOptions)
		r.Post("/permissions/issuance-preview", h.previewIssuance)
		r.Post("/", h.create)
		r.Patch("/{name}", h.update)
		r.Delete("/{name}", h.del)
	})
}

type roleHandler struct {
	auditor    *audit.Auditor
	db         *db.Store
	helmPolicy *auth.ProviderPolicy
	clusters   scope.ClusterLister
}

type roleDTO struct {
	Transferable *bool          `json:"transferable,omitempty"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Builtin      bool           `json:"builtin"`
	Permissions  []string       `json:"permissions"`
	Selections   panelChoiceSet `json:"selections,omitempty"`
}

func (h *roleHandler) catalog(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	caller := auth.UserFromContext(ctx)
	if caller == nil {
		accountDenied(w, req)
		return
	}
	perms, err := auth.LoadPrimaryPerms(ctx, h.db.DB, caller.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	actor := &auth.User{ID: caller.ID, Perms: perms}
	if !panelCan(actor, "roles:read") {
		accountDenied(w, req)
		return
	}
	keys := []string{}
	_, token := auth.MCPTokenFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	if !token && !sftp && panelCan(actor, "roles:create", "roles:edit", "roles:manage") {
		for _, group := range rbac.EditorCatalog {
			for _, option := range group.Permissions {
				if panelKeyGrantable(actor, option.Key) {
					keys = append(keys, option.Key)
				}
			}
		}
	}
	writeJSON(w, map[string]any{"groups": rbac.EditorCatalog, "grantableKeys": keys})
}

// panelKeyGrantable uses primary assignment permissions only. Selectors are
// checked separately against the actual targets requested for this key.
func panelKeyGrantable(actor *auth.User, key string) bool {
	return rbac.ValidPermission(key) && (actor.IsPrimaryAdmin() ||
		!isPrivilegedPermission(key) && !delegatesWorkloadAccess(key) && panelCan(actor, key))
}

func (h *roleHandler) list(w http.ResponseWriter, req *http.Request) {
	roles, err := h.loadRoles(req)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, roles)
}

// loadRoles returns every role with its permission set, in name order.
func (h *roleHandler) loadRoles(req *http.Request) ([]roleDTO, error) {
	ctx := req.Context()
	opts := &sql.TxOptions{ReadOnly: true}
	if h.db.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := h.db.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("begin panel role snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var actor *auth.User
	if user := auth.UserFromContext(ctx); user != nil {
		perms, err := auth.LoadPrimaryPerms(ctx, tx, user.ID)
		if err != nil {
			return nil, err
		}
		actor = &auth.User{ID: user.ID, Perms: perms}
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT name, description, builtin FROM roles r WHERE NOT EXISTS (
			SELECT 1 FROM workload_role_scopes s WHERE s.role_name=r.name) ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list panel roles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byName := map[string]*roleDTO{}
	out := []roleDTO{}
	for rows.Next() {
		var d roleDTO
		var builtin int
		if err := rows.Scan(&d.Name, &d.Description, &builtin); err != nil {
			return nil, fmt.Errorf("scan panel role: %w", err)
		}
		d.Builtin = builtin != 0
		d.Permissions = []string{}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate panel roles: %w", err)
	}
	for i := range out {
		byName[out[i].Name] = &out[i]
	}

	pRows, err := tx.QueryContext(ctx,
		`SELECT role_name, permission FROM role_permissions`)
	if err != nil {
		return nil, fmt.Errorf("list panel permissions: %w", err)
	}
	defer func() { _ = pRows.Close() }()
	for pRows.Next() {
		var name, perm string
		if err := pRows.Scan(&name, &perm); err != nil {
			return nil, fmt.Errorf("scan panel permission: %w", err)
		}
		if d := byName[name]; d != nil {
			d.Permissions = append(d.Permissions, perm)
		}
	}
	if err := pRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate panel permissions: %w", err)
	}
	for i := range out {
		sort.Strings(out[i].Permissions)
		out[i].Selections, err = readTargetSelections(ctx, tx, out[i].Name)
		if err != nil {
			return nil, err
		}
		if actor != nil {
			ok, err := canConveyPanelGrants(ctx, tx, actor, out[i].Permissions, out[i].Selections)
			if err != nil {
				return nil, err
			}
			out[i].Transferable = &ok
		}
	}
	return out, nil
}

// Authorize the actor's current primary assignment inside the same transaction as the definition.
func roleWriter(w http.ResponseWriter, req *http.Request, tx *sql.Tx, duty, name string, next []string) (*auth.User, bool) {
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return nil, false
	}
	if !panelCan(actor, "roles:read") || !panelCan(actor, "roles:manage", duty) {
		return nil, accountDenied(w, req)
	}
	if actor.IsPrimaryAdmin() {
		return actor, true
	}
	if name != "" {
		if !panelRoleWithinCeiling(w, req, tx, name, actor) {
			return nil, false
		}
		// A shared definition changes every current assignee, including those holding a different primary role.
		affected, err := roleColumn(req.Context(), tx, `SELECT DISTINCT u.role FROM user_role_bindings active JOIN users u ON u.id=active.user_id
 JOIN user_role_bindings primary_binding ON primary_binding.user_id=u.id AND primary_binding.role_name=u.role
 AND primary_binding.binding_kind='primary' AND primary_binding.cluster='local' AND primary_binding.namespace='*'
 WHERE active.role_name=? AND active.binding_kind='workload' ORDER BY u.role`, name)
		if err != nil {
			httperr.Write(w, req, err)
			return nil, false
		}
		for _, role := range affected {
			if !panelRoleWithinCeiling(w, req, tx, role, actor) {
				return nil, false
			}
		}
	}
	for _, key := range next {
		if !panelKeyGrantable(actor, key) {
			return nil, accountDenied(w, req)
		}
	}
	return actor, true
}

type roleCreateReq struct {
	Operation       string          `json:"operation,omitempty"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Permissions     []string        `json:"permissions"`
	Selections      *panelChoiceSet `json:"selections,omitempty"`
	IssuancePreview string          `json:"issuancePreview,omitempty"`
}

func (h *roleHandler) create(w http.ResponseWriter, req *http.Request) {
	var body roleCreateReq
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if body.Operation != "" && body.Operation != "create" {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if !identifierRE.MatchString(body.Name) {
		httperr.WriteMessage(w, req, messages.New("server.roles.invalid_role_name", nil))
		return
	}
	if msg, ok := validatePermissions(body.Permissions); !ok {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New(msg))
		return
	}
	id, err := h.issuanceScope(req.Context(), body.IssuancePreview != "")
	if err != nil {
		workloadError(w, req, err)
		return
	}
	live, err := h.selectionInputs(req.Context(), body.Name, body.Selections)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	tx, err := h.db.BeginUserManagement(req.Context())
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()

	actor, ok := roleWriter(w, req, tx, "roles:create", "", body.Permissions)
	if !ok {
		return
	}
	created, err := tx.ExecContext(req.Context(),
		`INSERT INTO roles(name, description, builtin) VALUES (?, ?, 0) ON CONFLICT(name) DO NOTHING`,
		body.Name, body.Description)
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("create panel role: %w", err))
		return
	}
	if n, err := created.RowsAffected(); err != nil {
		httperr.Write(w, req, fmt.Errorf("check panel role creation: %w", err))
		return
	} else if n == 0 {
		httperr.WriteMessage(w, req, messages.New("server.roles.role_already_exists", nil))
		return
	}
	choices, err := preparePanelSelections(req.Context(), tx, actor, body.Name, body.Permissions, body.Selections, live)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	planned := &workloadRole{Permissions: body.Permissions, Selections: choices}
	if _, err := reviewIssuance(req.Context(), tx, id, actor.ID, body.Name, nil, planned, false, body.IssuancePreview); err != nil {
		workloadError(w, req, err)
		return
	}
	if err := insertPermissions(req, tx, body.Name, body.Permissions); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := saveRoleSelections(req.Context(), tx, body.Name, choices); err != nil {
		httperr.Write(w, req, err)
		return
	}
	after, err := readWorkloadRole(req.Context(), tx, body.Name)
	if err == nil {
		err = h.commitPanelRole(req, tx, actor, body.Name, http.StatusCreated, "roles:create", nil, &after)
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSONCreated(w, roleDTO{Name: body.Name, Description: body.Description, Permissions: dedupSorted(body.Permissions), Selections: choices})
}

type roleUpdateReq struct {
	Operation       string          `json:"operation,omitempty"`
	Name            string          `json:"name,omitempty"`
	Description     *string         `json:"description,omitempty"`
	Permissions     *[]string       `json:"permissions,omitempty"`
	Selections      *panelChoiceSet `json:"selections,omitempty"`
	IssuancePreview string          `json:"issuancePreview,omitempty"`
}

func (h *roleHandler) update(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	var body roleUpdateReq
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if body.Operation != "" && body.Operation != "edit" || body.Name != "" && body.Name != name {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if (body.Selections != nil || body.IssuancePreview != "") && body.Permissions == nil {
		workloadError(w, req, errScopeEligibility)
		return
	}
	id, err := h.issuanceScope(req.Context(), body.IssuancePreview != "")
	if err != nil {
		workloadError(w, req, err)
		return
	}
	var options panelOptions
	if body.Permissions != nil {
		options, err = h.selectionInputs(req.Context(), name, body.Selections)
		if err != nil {
			workloadError(w, req, err)
			return
		}
	}
	scopes, live, err := h.sharedRoleScopes(req, name)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	tx, err := h.db.BeginUserManagement(req.Context())
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	builtin, found, err := roleBuiltin(req, tx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !found {
		httperr.WriteMessage(w, req, messages.New("server.roles.role_not_found", nil))
		return
	}
	// The admin role is the cluster's last-resort authority — its wildcard
	// must stay intact, so it can't be edited. operator/viewer are editable.
	if builtin && (name == rbac.RoleAdmin || name == assignedServersOnly) {
		httperr.WriteMessage(w, req, messages.New("server.roles.admin_not_editable", nil))
		return
	}
	var choices panelChoiceSet
	var proposed []string
	if body.Permissions != nil {
		proposed = *body.Permissions
		if msg, ok := validatePermissions(proposed); !ok {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New(msg))
			return
		}
	}
	actor, ok := roleWriter(w, req, tx, "roles:edit", name, proposed)
	if !ok {
		return
	}
	if builtin && !panelCan(actor, "roles:manage") {
		accountDenied(w, req)
		return
	}
	before, err := readWorkloadRole(req.Context(), tx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if body.Permissions != nil {
		choices, err = preparePanelSelections(req.Context(), tx, actor, name, *body.Permissions, body.Selections, options)
		if err != nil {
			workloadError(w, req, err)
			return
		}
		body.Selections = &choices
	}
	if err := sharedEditAllowed(req, tx, name, body, scopes, live); err != nil {
		workloadError(w, req, err)
		return
	}

	if body.Permissions != nil {
		planned := &workloadRole{Permissions: *body.Permissions, Selections: choices}
		if _, err := reviewIssuance(req.Context(), tx, id, actor.ID, name, &before, planned, false, body.IssuancePreview); err != nil {
			workloadError(w, req, err)
			return
		}
		if !h.replaceRolePermissions(w, req, tx, name, *body.Permissions, choices) {
			return
		}
	}
	if body.Description != nil {
		if _, err := tx.ExecContext(req.Context(),
			`UPDATE roles SET description = ?, updated_at = ? WHERE name = ?`,
			*body.Description, db.NowTimestamp(), name); err != nil {
			httperr.Write(w, req, fmt.Errorf("update panel role description: %w", err))
			return
		}
	}
	after, err := readWorkloadRole(req.Context(), tx, name)
	if err == nil {
		err = h.commitPanelRole(req, tx, actor, name, http.StatusOK, "roles:edit", &before, &after)
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	roles, err := h.loadRoles(req)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	for _, r := range roles {
		if r.Name == name {
			writeJSON(w, r)
			return
		}
	}
	httperr.WriteMessage(w, req, messages.New("server.roles.role_not_found", nil))
}

func (h *roleHandler) del(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	// Keep the in-use check and deletion atomic with supplemental grants.
	// Otherwise deleting/recreating a role could widen an orphaned binding.
	tx, err := h.db.BeginUserManagement(req.Context())
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	builtin, found, err := roleBuiltin(req, tx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !found {
		httperr.WriteMessage(w, req, messages.New("server.roles.role_not_found", nil))
		return
	}
	if builtin {
		httperr.WriteMessage(w, req, messages.New("server.roles.builtin_not_deletable", nil))
		return
	}
	actor, ok := roleWriter(w, req, tx, "roles:delete", name, nil)
	if !ok {
		return
	}
	before, err := readWorkloadRole(req.Context(), tx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	provider, err := h.ssoRoleUser(req.Context(), tx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if provider != "" {
		httperr.WriteMessage(w, req, messages.New("server.roles.in_use_by_sso", map[string]any{"provider": provider}))
		return
	}
	var inUse int
	if err := tx.QueryRowContext(req.Context(),
		`SELECT COUNT(*) FROM user_role_bindings WHERE role_name = ? AND binding_kind IN ('primary','workload')`, name).Scan(&inUse); err != nil {
		httperr.Write(w, req, fmt.Errorf("check panel role assignments: %w", err))
		return
	}
	if inUse > 0 {
		httperr.WriteMessage(w, req, messages.New("server.roles.role_in_use", nil))
		return
	}

	if err := saveRoleSelections(req.Context(), tx, name, nil); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if _, err := tx.ExecContext(req.Context(), `DELETE FROM role_permissions WHERE role_name = ?`, name); err != nil {
		httperr.Write(w, req, fmt.Errorf("delete panel role permissions: %w", err))
		return
	}
	if _, err := tx.ExecContext(req.Context(), `DELETE FROM roles WHERE name = ?`, name); err != nil {
		httperr.Write(w, req, fmt.Errorf("delete panel role: %w", err))
		return
	}
	if err := h.commitPanelRole(req, tx, actor, name, http.StatusNoContent, "roles:delete", &before, nil); err != nil {
		httperr.Write(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func roleBuiltin(req *http.Request, q db.Reader, name string) (builtin, found bool, err error) {
	var b int
	err = q.QueryRowContext(req.Context(), `SELECT builtin FROM roles r WHERE name = ? AND NOT EXISTS
		(SELECT 1 FROM workload_role_scopes s WHERE s.role_name=r.name)`, name).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("read panel role kind: %w", err)
	}
	return b != 0, true, nil
}

// ssoGuardCfg is the part of the "auth" config row the role deletion guard
// reads: each provider's rules and fallback, and the Helm override's.
type ssoGuardCfg struct {
	Providers []struct {
		Name        string          `json:"name"`
		RoleRules   []auth.RoleRule `json:"roleRules"`
		DefaultRole string          `json:"defaultRole"`
	} `json:"providers"`
	HelmOverride *struct {
		RoleRules   []auth.RoleRule `json:"roleRules"`
		DefaultRole string          `json:"defaultRole"`
	} `json:"helmOverride"`
}

// ruleTargetsRole reports whether any rule assigns role.
func ruleTargetsRole(rules []auth.RoleRule, role string) bool {
	for _, r := range rules {
		if r.Role == role {
			return true
		}
	}
	return false
}

// ssoRoleUser returns the name of the SSO provider whose rules or fallback
// role name role ("helm" for the Helm policy or its dashboard override), or ""
// when no provider uses it. Old-form roleMappings only name built-in roles,
// which cannot be deleted, so they are not checked. q is the caller's
// user-management transaction, so the check and the deletion are atomic.
func (h *roleHandler) ssoRoleUser(ctx context.Context, q db.Reader, role string) (string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM config WHERE key = 'auth'`).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read auth config: %w", err)
	}
	if err == nil {
		var c ssoGuardCfg
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return "", fmt.Errorf("decode auth config: %w", err)
		}
		for _, p := range c.Providers {
			if p.DefaultRole == role || ruleTargetsRole(p.RoleRules, role) {
				return p.Name, nil
			}
		}
		if ov := c.HelmOverride; ov != nil && (ov.DefaultRole == role || ruleTargetsRole(ov.RoleRules, role)) {
			return auth.HelmProviderName, nil
		}
	}
	if hp := h.helmPolicy; hp != nil && (hp.DefaultRole == role || ruleTargetsRole(hp.Rules, role)) {
		return auth.HelmProviderName, nil
	}
	return "", nil
}

// validatePermissions rejects the "*" wildcard (reserved for the
// built-in admin role) and any key not in the catalog.
func validatePermissions(perms []string) (string, bool) {
	for _, p := range perms {
		if p == "*" {
			return "the wildcard permission cannot be granted to a custom role", false
		}
		if !rbac.ValidPermission(p) {
			return "unknown permission: " + p, false
		}
	}
	return "", true
}

// replaceRolePermissions checks lockout and changes the role under the same
// user-management lock. The caller has already checked the delegation ceiling.
func (h *roleHandler) replaceRolePermissions(w http.ResponseWriter, req *http.Request, tx *sql.Tx, name string, permissions []string, choices panelChoiceSet) bool {
	if msg, err := userManagementGuard(req, db.Roles{Reader: tx}, name, permissions); err != nil {
		httperr.Write(w, req, err)
		return false
	} else if msg != "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New(msg))
		return false
	}
	before, err := h.db.ManagementState(req.Context(), tx)
	if err != nil {
		httperr.Write(w, req, err)
		return false
	}
	if _, err := tx.ExecContext(req.Context(),
		`DELETE FROM role_permissions WHERE role_name = ?`, name); err != nil {
		httperr.Write(w, req, fmt.Errorf("clear panel role permissions: %w", err))
		return false
	}
	if err := insertPermissions(req, tx, name, permissions); err != nil {
		httperr.Write(w, req, err)
		return false
	}
	if err := h.db.PreserveManagement(req.Context(), tx, before); err != nil {
		if errors.Is(err, db.ErrLastPrimaryAdmin) || errors.Is(err, db.ErrLastUsableManager) {
			httperr.WriteCode(w, req, http.StatusConflict, err)
		} else {
			httperr.Write(w, req, err)
		}
		return false
	}
	if err := saveRoleSelections(req.Context(), tx, name, choices); err != nil {
		httperr.Write(w, req, err)
		return false
	}
	if _, err := tx.ExecContext(req.Context(),
		`UPDATE roles SET updated_at = ? WHERE name = ?`, db.NowTimestamp(), name); err != nil {
		httperr.Write(w, req, fmt.Errorf("update panel role timestamp: %w", err))
		return false
	}
	return true
}

// userManagementGuard applies the user-administration lockout guards
// (the same ones users.update applies to a primary-role change) to a
// permission change on role. It returns a refusal message when the new
// permissions drop users:manage from a role that grants it today and
// either the role is the caller's own primary role, or every user who can
// manage users holds that role. An empty message means the change may
// proceed.
func userManagementGuard(req *http.Request, roles db.Roles, role string, perms []string) (string, error) {
	if permsGrantUserManagement(perms) {
		return "", nil
	}
	grantsNow, err := roles.RoleGrantsUserManagement(req.Context(), role)
	if err != nil {
		return "", err
	}
	if !grantsNow {
		return "", nil
	}
	if caller := auth.UserFromContext(req.Context()); caller != nil && caller.Role == role {
		return "cannot remove your own user-management access", nil
	}
	total, err := roles.UserManagerCount(req.Context())
	if err != nil {
		return "", err
	}
	others, err := roles.UserManagerCountExcludingRole(req.Context(), role)
	if err != nil {
		return "", err
	}
	if total > 0 && others == 0 {
		return "cannot remove user management from the role every user manager holds", nil
	}
	return "", nil
}

// permsGrantUserManagement reports whether a permission list includes
// users:manage or the "*" wildcard.
func permsGrantUserManagement(perms []string) bool {
	for _, p := range perms {
		if p == "users:manage" || p == "*" {
			return true
		}
	}
	return false
}

func insertPermissions(req *http.Request, tx *sql.Tx, role string, perms []string) error {
	for _, p := range dedupSorted(perms) {
		if _, err := tx.ExecContext(req.Context(),
			`INSERT INTO role_permissions(role_name, permission) VALUES (?, ?)`, role, p); err != nil {
			return fmt.Errorf("insert panel permission: %w", err)
		}
	}
	return nil
}

func dedupSorted(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
