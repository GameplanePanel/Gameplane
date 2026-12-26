package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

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
		allowed, err := panelHoldersWithinCeiling(req.Context(), tx, actor, name)
		if err != nil {
			httperr.Write(w, req, err)
			return nil, false
		}
		if !allowed {
			return nil, accountDenied(w, req)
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
	if err := h.checkNewPanelRole(req.Context(), tx, actor, body.Name); err != nil {
		workloadError(w, req, err)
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
	providers, err := h.ssoRoleReferences(req.Context(), tx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if provider, used := providers[name]; used {
		httperr.WriteMessage(w, req, messages.New("server.roles.in_use_by_sso", map[string]any{"provider": provider}))
		return
	}
	inUse, err := assignedRole(req.Context(), tx, name)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if inUse {
		httperr.WriteMessage(w, req, messages.New("server.roles.role_in_use", nil))
		return
	}
	before, err := readWorkloadRole(req.Context(), tx, name)
	if err != nil {
		httperr.Write(w, req, err)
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
