package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func mountLocalServerRoles(r chi.Router, h membershipHandler) {
	const path = "/servers/{name}/access/roles"
	r.Post(path, h.localRole)
	r.Delete(path+"/{role}", h.localRole)
}

// Creating and deleting unassigned definitions has no effect on memberships.
// Existing assignments continue to use the reviewed member-change endpoints.
func (h membershipHandler) localRole(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	bound, ok := access.ServerFrom(ctx)
	u := auth.UserFromContext(ctx)
	if !ok || u == nil {
		http.NotFound(w, r)
		return
	}
	t := bound.Server.Target
	// A stale create must never place the new role on a same-named replacement.
	if r.Header.Get("X-Gameplane-Server-UID") != t.UID {
		writeAccessError(w, r, db.ErrAccessConflict)
		return
	}
	var role access.RoleOption
	role.ServerOnly = true
	duty, operation, status := "invite", "create-server-role", http.StatusCreated
	if r.Method == http.MethodDelete {
		duty, operation, status = "remove", "delete-server-role", http.StatusNoContent
		role.ID = chi.URLParam(r, "role")
	} else {
		var body struct {
			Name   string     `json:"name"`
			Grants []sa.Grant `json:"grants"`
		}
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		role.Name, role.Grants = strings.TrimSpace(body.Name), body.Grants
		if role.Name == "" || len([]rune(role.Name)) > 128 || len(role.Grants) == 0 || len(role.Grants) > 256 {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
	}
	server, err := freshMemberServer(ctx, bound.Server)
	if err != nil {
		writeAccessError(w, r, err)
		return
	}
	tx, err := h.store.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, _, ok := checkMemberOperation(w, r, tx, u.ID, server, duty)
	if !ok {
		return
	}
	if r.Method == http.MethodDelete {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT name,grants FROM server_access_roles WHERE id=?
			AND target_registration_uid=? AND target_namespace_uid=? AND target_server_uid=?`, role.ID, t.RegistrationUID, t.NamespaceUID, t.UID).Scan(&role.Name, &raw)
		if err != nil {
			writeAccessError(w, r, fmt.Errorf("read local server role: %w", err))
			return
		}
		if err := json.Unmarshal([]byte(raw), &role.Grants); err != nil {
			httperr.Write(w, r, fmt.Errorf("decode local server role: %w", err))
			return
		}
		if !actor.CanRemove(role.Grants) {
			httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
			return
		}
		err = deleteUnusedLocalRole(ctx, tx, role.ID)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
	} else {
		if err := db.ValidateRoleGrants(ctx, tx, nil, role.Grants); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if !actor.CanTransfer(role.Grants) {
			httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
			return
		}
		role.ID = "srv-" + strings.ToLower(rand.Text())
		raw, err := json.Marshal(role.Grants)
		if err != nil {
			httperr.Write(w, r, fmt.Errorf("encode local server role: %w", err))
			return
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO server_access_roles(id,name,grants,target_registration_uid,target_namespace_uid,target_server_uid)
			VALUES (?,?,?,?,?,?) ON CONFLICT DO NOTHING`, role.ID, role.Name, string(raw), t.RegistrationUID, t.NamespaceUID, t.UID)
		if err != nil {
			httperr.Write(w, r, fmt.Errorf("create local server role: %w", err))
			return
		}
		changed, err := result.RowsAffected()
		if err != nil {
			httperr.Write(w, r, fmt.Errorf("count created local server roles: %w", err))
			return
		}
		if changed != 1 {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
		httperr.Write(w, r, fmt.Errorf("advance local server role revision: %w", err))
		return
	}
	audit.AttributeServer(ctx, targetScope(t), "members."+duty, t.Name, t.UID)
	if err := commitPolicyChange(r, tx, h.auditor, u, role.ID, status, operation, rand.Text(), map[string]any{
		"scope": targetScope(t), "serverUid": t.UID, "role": role,
	}); err != nil {
		httperr.Write(w, r, err)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(status)
		return
	}
	writeJSONCreated(w, role)
}

func deleteUnusedLocalRole(ctx context.Context, tx *sql.Tx, id string) error {
	// Preserve live memberships, reviewed workload references and Blocks. SQLite
	// does not enforce FKs in the shipped configuration.
	result, err := tx.ExecContext(ctx, `DELETE FROM server_access_roles WHERE id=? AND target_server_uid<>''
		AND NOT EXISTS (SELECT 1 FROM server_access_member_roles m WHERE m.role_id=server_access_roles.id)
		AND NOT EXISTS (SELECT 1 FROM workload_role_inheritance i WHERE i.server_role_id=server_access_roles.id)
		AND NOT EXISTS (SELECT 1 FROM access_blocks b WHERE b.subject_role=server_access_roles.id)`, id)
	if err != nil {
		return fmt.Errorf("delete local server role: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count deleted local server roles: %w", err)
	}
	if n != 1 {
		return db.ErrAccessConflict
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO deleted_server_role_ids(id) VALUES (?)", id)
	if err != nil {
		return fmt.Errorf("reserve deleted local server role ID: %w", err)
	}
	return nil
}
