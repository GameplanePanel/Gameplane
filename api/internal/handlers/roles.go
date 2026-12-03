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

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountRoles wires the role-management surface: the permission catalog
// plus CRUD over custom roles. RBAC gates GET on roles:read and writes
// on roles:manage. It is MountRolesWithHelm with no Helm OIDC provider.
func MountRoles(r chi.Router, store *db.Store) {
	MountRolesWithHelm(r, store, nil)
}

// MountRolesWithHelm is MountRoles for an install with a Helm-configured OIDC
// provider: helmPolicy is the policy loaded at startup, so deleting a role the
// Helm rules or fallback name is refused (spec 034). nil means no Helm provider.
func MountRolesWithHelm(r chi.Router, store *db.Store, helmPolicy *auth.ProviderPolicy, workloads ...scope.ClusterLister) {
	h := &roleHandler{db: store, helmPolicy: helmPolicy}
	if len(workloads) > 0 {
		h.clusters = workloads[0]
	}
	r.Route("/roles", func(r chi.Router) {
		r.Get("/", h.list)
		// Register the literal path before the {name} param so it isn't
		// captured as a role named "permissions".
		r.Get("/permissions", h.catalog)
		r.Get("/permissions/options", h.selectionOptions)
		r.Post("/", h.create)
		r.Patch("/{name}", h.update)
		r.Delete("/{name}", h.del)
	})
}

type roleHandler struct {
	db         *db.Store
	helmPolicy *auth.ProviderPolicy
	clusters   scope.ClusterLister
}

type roleDTO struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Builtin     bool           `json:"builtin"`
	Permissions []string       `json:"permissions"`
	Selections  panelChoiceSet `json:"selections,omitempty"`
}

func (h *roleHandler) catalog(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"groups": rbac.Catalog})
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
	rows, err := h.db.DB.QueryContext(req.Context(),
		`SELECT name, description, builtin FROM roles r WHERE NOT EXISTS (
			SELECT 1 FROM workload_role_scopes s WHERE s.role_name=r.name) ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	byName := map[string]*roleDTO{}
	out := []roleDTO{}
	for rows.Next() {
		var d roleDTO
		var builtin int
		if err := rows.Scan(&d.Name, &d.Description, &builtin); err != nil {
			return nil, err
		}
		d.Builtin = builtin != 0
		d.Permissions = []string{}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		byName[out[i].Name] = &out[i]
	}

	pRows, err := h.db.DB.QueryContext(req.Context(),
		`SELECT role_name, permission FROM role_permissions`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = pRows.Close() }()
	for pRows.Next() {
		var name, perm string
		if err := pRows.Scan(&name, &perm); err != nil {
			return nil, err
		}
		if d := byName[name]; d != nil {
			d.Permissions = append(d.Permissions, perm)
		}
	}
	if err := pRows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		sort.Strings(out[i].Permissions)
		out[i].Selections, err = readTargetSelections(req.Context(), h.db.DB, out[i].Name)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

type roleCreateReq struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Permissions []string        `json:"permissions"`
	Selections  *panelChoiceSet `json:"selections,omitempty"`
}

func (h *roleHandler) create(w http.ResponseWriter, req *http.Request) {
	var body roleCreateReq
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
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
	if !isFullAdmin(auth.UserFromContext(req.Context())) {
		for _, p := range body.Permissions {
			if isPrivilegedPermission(p) {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
		}
	}

	live, err := h.selectionInputs(req.Context(), body.Name, body.Selections, body.Permissions)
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

	if _, err := tx.ExecContext(req.Context(),
		`INSERT INTO roles(name, description, builtin) VALUES (?, ?, 0)`,
		body.Name, body.Description); err != nil {
		// A duplicate name is a client error, not a 500.
		httperr.WriteMessage(w, req, messages.New("server.roles.role_already_exists", nil))
		return
	}
	choices, err := preparePanelSelections(req.Context(), tx, auth.UserFromContext(req.Context()), body.Name, body.Permissions, body.Selections, live)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if err := insertPermissions(req, tx, body.Name, body.Permissions); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := savePanelSelections(req.Context(), tx, body.Name, choices); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := tx.Commit(); err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSONCreated(w, roleDTO{Name: body.Name, Description: body.Description, Permissions: dedupSorted(body.Permissions), Selections: choices})
}

type roleUpdateReq struct {
	Description *string         `json:"description,omitempty"`
	Permissions *[]string       `json:"permissions,omitempty"`
	Selections  *panelChoiceSet `json:"selections,omitempty"`
}

func (h *roleHandler) update(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	var body roleUpdateReq
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if body.Selections != nil && body.Permissions == nil {
		workloadError(w, req, errScopeEligibility)
		return
	}
	var options panelOptions
	var err error
	if body.Permissions != nil {
		options, err = h.selectionInputs(req.Context(), name, body.Selections, *body.Permissions)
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
	if body.Permissions != nil {
		choices, err = preparePanelSelections(req.Context(), tx, auth.UserFromContext(req.Context()), name, *body.Permissions, body.Selections, options)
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
		if msg, ok := validatePermissions(*body.Permissions); !ok {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New(msg))
			return
		}
		if !isFullAdmin(auth.UserFromContext(req.Context())) {
			adds, err := addsPrivileged(req.Context(), tx, name, *body.Permissions)
			if err != nil {
				httperr.Write(w, req, err)
				return
			}
			if adds {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
		}
		if msg, err := userManagementGuard(req, db.Roles{Reader: tx}, name, *body.Permissions); err != nil {
			httperr.Write(w, req, err)
			return
		} else if msg != "" {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New(msg))
			return
		}
	}

	if body.Description != nil {
		if _, err := tx.ExecContext(req.Context(),
			`UPDATE roles SET description = ?, updated_at = ? WHERE name = ?`,
			*body.Description, db.NowTimestamp(), name); err != nil {
			httperr.Write(w, req, err)
			return
		}
	}
	if body.Permissions != nil {
		if _, err := tx.ExecContext(req.Context(),
			`DELETE FROM role_permissions WHERE role_name = ?`, name); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if err := insertPermissions(req, tx, name, *body.Permissions); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if err := savePanelSelections(req.Context(), tx, name, choices); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if _, err := tx.ExecContext(req.Context(),
			`UPDATE roles SET updated_at = ? WHERE name = ?`, db.NowTimestamp(), name); err != nil {
			httperr.Write(w, req, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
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
		httperr.Write(w, req, err)
		return
	}
	if inUse > 0 {
		httperr.WriteMessage(w, req, messages.New("server.roles.role_in_use", nil))
		return
	}

	// SQLite may have FK cascades disabled.
	if err := savePanelSelections(req.Context(), tx, name, nil); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if _, err := tx.ExecContext(req.Context(), `DELETE FROM role_permissions WHERE role_name = ?`, name); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if _, err := tx.ExecContext(req.Context(), `DELETE FROM roles WHERE name = ?`, name); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := tx.Commit(); err != nil {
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
		return false, false, err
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
			return err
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
