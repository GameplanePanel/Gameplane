package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

type roleDTO struct {
	Transferable *bool          `json:"transferable,omitempty"`
	Editable     *bool          `json:"editable,omitempty"`
	Deletable    *bool          `json:"deletable,omitempty"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Builtin      bool           `json:"builtin"`
	Permissions  []string       `json:"permissions"`
	Selections   panelChoiceSet `json:"selections,omitempty"`
	// Defaults is what an editable built-in role shipped with. The role editor
	// loads it for a reset; saving it is an ordinary PATCH.
	Defaults *rbac.RoleDefaults `json:"defaults,omitempty"`
}

func (h *roleHandler) catalog(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	actor, err := panelRoleReader(ctx, h.db.DB)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	keys := []string{}
	if isPanelSession(ctx) && panelCan(actor, "roles:create", "roles:edit", "roles:manage") {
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
		workloadError(w, req, err)
		return
	}
	writeJSON(w, roles)
}

// loadRoles returns every role with its permission set, in name order.
func (h *roleHandler) loadRoles(req *http.Request) ([]roleDTO, error) {
	ctx := req.Context()
	verified, err := h.panelRoleScopes(req)
	if err != nil {
		return nil, err
	}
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
	actions := panelRoleActions{verified: verified}
	if req.Method == http.MethodGet {
		actor, err = panelRoleReader(ctx, tx)
		if err != nil {
			return nil, err
		}
		actions.edit = isPanelSession(ctx) && panelCan(actor, "roles:manage", "roles:edit")
		actions.remove = isPanelSession(ctx) && panelCan(actor, "roles:manage", "roles:delete")
		if actions.remove {
			actions.providers, err = h.ssoRoleReferences(ctx, tx)
			if errors.Is(err, errInvalidRoleMappings) {
				actions.remove = false
			} else if err != nil {
				return nil, err
			}
		}
	} else if user := auth.UserFromContext(ctx); user != nil {
		// PATCH may remove the actor's own roles:read. Its response still
		// describes the saved definition without a second authorization.
		perms, err := auth.LoadPrimaryPerms(ctx, tx, user.ID)
		if err != nil {
			return nil, err
		}
		actor = &auth.User{ID: user.ID, Perms: perms}
	}
	usage := make(map[string]panelRoleUsage)
	rows, err := tx.QueryContext(ctx,
		`SELECT name,description,builtin,r.name IN (`+assignedRoleNames+`),
			r.name IN (SELECT role_name FROM user_role_bindings WHERE binding_kind='workload')
			FROM roles r WHERE NOT EXISTS (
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
		var used panelRoleUsage
		if err := rows.Scan(&d.Name, &d.Description, &builtin, &used.assigned, &used.shared); err != nil {
			return nil, fmt.Errorf("scan panel role: %w", err)
		}
		usage[d.Name] = used
		d.Builtin = builtin != 0
		if d.Builtin {
			d.Defaults = rbac.DefaultsFor(d.Name)
		}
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
			ok = ok && isPanelSession(ctx)
			out[i].Transferable = &ok
			if req.Method == http.MethodGet {
				if err := actions.project(req, tx, actor, &out[i], usage[out[i].Name]); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}
