package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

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
