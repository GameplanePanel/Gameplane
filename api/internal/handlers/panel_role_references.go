package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// Some SQLite installations have foreign keys disabled. A legacy binding or
// an account whose primary binding is missing still owns its role reference.
// The check protects the records without granting the account any access.
const accountRoleNames = `SELECT role_name FROM user_role_bindings UNION ALL SELECT role FROM users`

// A declared workload role can release its own inheritance on deletion.
// Undeclared inheritance cannot be reviewed through panel role deletion.
const assignedRoleNames = accountRoleNames + `
	UNION ALL SELECT i.role_name FROM workload_role_inheritance i WHERE NOT EXISTS
		(SELECT 1 FROM workload_role_scopes s WHERE s.role_name=i.role_name)`

func assignedRole(ctx context.Context, q db.Reader, name string) (bool, error) {
	var assigned bool
	if err := q.QueryRowContext(ctx, "SELECT ? IN ("+assignedRoleNames+")", name).Scan(&assigned); err != nil {
		return false, fmt.Errorf("check role assignments: %w", err)
	}
	return assigned, nil
}

// A new role must start from exactly the submitted definition. Never join it
// to unreviewed permissions, selections, assignments or inheritance left by
// an incomplete import or an old write that depended on SQLite cascades.
func checkNewRoleReferences(ctx context.Context, q db.Reader, name string) error {
	var stale bool
	err := q.QueryRowContext(ctx, `SELECT ? IN (`+accountRoleNames+`
		UNION ALL SELECT role_name FROM role_permissions
		UNION ALL SELECT role_name FROM workload_permission_targets
		UNION ALL SELECT role_name FROM workload_role_scopes
		UNION ALL SELECT role_name FROM workload_role_inheritance)`, name).Scan(&stale)
	if err != nil {
		return fmt.Errorf("check new role references: %w", err)
	}
	if stale {
		return errScopeChanged
	}
	return nil
}

func (h *roleHandler) checkNewPanelRole(ctx context.Context, q db.Reader, actor *auth.User, name string) error {
	exists, err := (db.Roles{Reader: q}).RoleExists(ctx, name)
	if err != nil {
		return fmt.Errorf("check proposed panel role name: %w", err)
	}
	if exists {
		return messages.New("server.roles.role_already_exists", nil)
	}
	if err := checkNewRoleReferences(ctx, q, name); err != nil {
		return err
	}
	if actor.IsPrimaryAdmin() {
		// The primary administrator provisions names declared by Helm.
		return nil
	}
	providers, err := h.ssoRoleReferences(ctx, q)
	if err != nil {
		return err
	}
	if _, referenced := providers[name]; referenced {
		return errScopeDenied
	}
	return nil
}

var errInvalidRoleMappings = errors.New("invalid stored sign-in role mappings")

// Protect configured names even for disabled providers or temporarily
// overridden Helm settings. The legacy mappings only name built-ins.
func (h *roleHandler) ssoRoleReferences(ctx context.Context, q db.Reader) (map[string]string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT value FROM config WHERE key='auth'`).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read auth config for role references: %w", err)
	}
	var c ssoGuardCfg
	if err == nil {
		if !strings.HasPrefix(strings.TrimSpace(raw), "{") || !strictjson.UniqueFields(json.NewDecoder(strings.NewReader(raw))) {
			return nil, errInvalidRoleMappings
		}
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, fmt.Errorf("%w: %w", errInvalidRoleMappings, err)
		}
	}
	out := make(map[string]string)
	add := func(provider, fallback string, rules []auth.RoleRule) {
		for _, rule := range rules {
			if _, found := out[rule.Role]; !found && rule.Role != "" {
				out[rule.Role] = provider
			}
		}
		if _, found := out[fallback]; !found && fallback != "" && fallback != "deny" {
			out[fallback] = provider
		}
	}
	for _, p := range c.Providers {
		add(p.Name, p.DefaultRole, p.RoleRules)
	}
	if ov := c.HelmOverride; ov != nil {
		add(auth.HelmProviderName, ov.DefaultRole, ov.RoleRules)
	}
	if hp := h.helmPolicy; hp != nil {
		add(auth.HelmProviderName, hp.DefaultRole, hp.Rules)
	}
	return out, nil
}
