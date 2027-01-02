package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func (h *userHandler) del(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	u := auth.UserFromContext(req.Context())
	if u != nil && u.ID == id {
		httperr.WriteMessage(w, req, messages.New("server.users.cannot_delete_self", nil))
		return
	}
	ctx := withAccountOwners(req.Context())
	req = req.WithContext(ctx)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	roles := db.Roles{Reader: tx}
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return
	}
	if !panelCan(actor, "users:manage", "users:delete") || !panelCan(actor, "users:read", "users:profile:read") {
		accountDenied(w, req)
		return
	}
	if !allowTargetChangeAs(w, req, tx, id, actor) {
		return
	}
	// Don't delete the last user who can manage users.
	if managesNow, err := roles.UserManagesUsers(ctx, id); err != nil {
		httperr.Write(w, req, err)
		return
	} else if managesNow {
		count, err := roles.UserManagerCount(ctx)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if count <= 1 {
			httperr.WriteMessage(w, req, messages.New("server.users.cannot_delete_last_manager", nil))
			return
		}
	}
	// Revoke account access and close pending reset reviews in the same
	// transaction as the deletion audit. Retain all prior review decisions.
	before, err := h.db.ManagementState(ctx, tx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	prior, err := readPrimaryAssignment(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := h.db.DeleteUserAsTx(ctx, tx, id, actor.ID); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !h.preserveAdmin(w, req, tx, before) {
		return
	}
	if err := h.commitPrimary(req, tx, actor, id, http.StatusNoContent, "primary:remove", prior, nil); err != nil {
		httperr.Write(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// updateUserReq carries optional updates. nil means "leave unchanged"
// — pointer-vs-empty-string lets a caller clear an email by sending
// "" without ambiguity.
type updateUserReq struct {
	DisplayName *string `json:"displayName,omitempty"`
	Email       *string `json:"email,omitempty"`
	Role        *string `json:"role,omitempty"`
	// RoleSource "sso" returns an SSO user to SSO control (spec 034, OD-6):
	// the source becomes sso_pending and the role stays until the user's
	// next sign-in applies the rules. It cannot be combined with Role.
	RoleSource *string `json:"roleSource,omitempty"`
}

func (h *userHandler) update(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	var body *updateUserReq
	if !strictJSONBody(w, req, &body, 1<<20) || body == nil {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if body.Email != nil && *body.Email != "" && !bareEmail(*body.Email) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_email", nil))
		return
	}
	if body.RoleSource != nil {
		if *body.RoleSource != db.RoleSourceSSO {
			httperr.WriteMessage(w, req, messages.New("server.users.role_source_invalid", nil))
			return
		}
		if body.Role != nil {
			httperr.WriteMessage(w, req, messages.New("server.users.role_source_with_role", nil))
			return
		}
	}
	ctx := withAccountOwners(req.Context())
	req = req.WithContext(ctx)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	roles := db.Roles{Reader: tx}
	// Authorize role changes under the same writer lock as the update.
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return
	}
	if !panelCan(actor, "users:profile:read", "users:read") {
		accountDenied(w, req)
		return
	}
	var prior *primaryAssignment
	if body.Role != nil || body.RoleSource != nil {
		if !panelCan(actor, "users:assignRole", "users:manage") || !panelCan(actor, "roles:read") {
			accountDenied(w, req)
			return
		}
		if (body.DisplayName != nil || body.Email != nil) && !panelCan(actor, "users:edit", "users:manage") {
			accountDenied(w, req)
			return
		}
		prior, err = readPrimaryAssignment(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
			return
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !panelRoleWithinCeiling(w, req, tx, prior.Role, actor) {
			return
		}
	} else if !panelCan(actor, "users:edit", "users:manage") {
		accountDenied(w, req)
		return
	}
	if body.Role != nil {
		if ok, err := roles.PanelRoleExists(ctx, *body.Role); err != nil {
			httperr.Write(w, req, err)
			return
		} else if !ok {
			httperr.WriteMessage(w, req, messages.New("server.users.invalid_role", nil))
			return
		}
	}
	if !allowTargetChangeAs(w, req, tx, id, actor) {
		return
	}
	if body.Role != nil && !panelRoleWithinCeiling(w, req, tx, *body.Role, actor) {
		return
	}
	caller := auth.UserFromContext(ctx)
	if body.Role != nil {
		newGrantsManage, err := roles.RoleGrantsUserManagement(ctx, *body.Role)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		selfChanging := caller != nil && caller.ID == id && *body.Role != caller.Role
		// Safety net: don't let a user strip their own ability to manage
		// users (the generalization of the old "don't demote yourself out
		// of admin" guard) — someone else must do it.
		if selfChanging && !newGrantsManage {
			httperr.WriteMessage(w, req, messages.New("server.users.cannot_remove_own_management", nil))
			return
		}
		// System-wide safety net: never demote the last user who can manage
		// users, or the cluster loses all user administration.
		if !newGrantsManage {
			if managesNow, err := roles.UserManagesUsers(ctx, id); err != nil {
				httperr.Write(w, req, err)
				return
			} else if managesNow {
				count, err := roles.UserManagerCount(ctx)
				if err != nil {
					httperr.Write(w, req, err)
					return
				}
				if count <= 1 {
					httperr.WriteMessage(w, req, messages.New("server.users.cannot_demote_last_manager", nil))
					return
				}
			}
		}
	}
	if body.RoleSource != nil {
		// Read in the user-management transaction, so the check and the
		// write below are serialized with role changes and sign-in resyncs.
		linked, err := hasSSOLink(ctx, tx, id)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !linked {
			if ok, err := userExists(ctx, tx, id); err != nil {
				httperr.Write(w, req, err)
				return
			} else if !ok {
				httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
				return
			}
			httperr.WriteMessage(w, req, messages.New("server.users.role_source_not_sso", nil))
			return
		}
	}

	if body.Role != nil || body.RoleSource != nil || body.Email != nil {
		// Changing the recipient or authority cancels the old secret, even
		// when another edit later restores the original values.
		if _, err := tx.ExecContext(ctx, `UPDATE member_account_invitations SET token_hash=NULL, expires_at=0
			WHERE user_id=? AND (primary_role<>COALESCE(?, primary_role) OR email<>COALESCE(?, email) OR ?)`,
			id, body.Role, body.Email, body.RoleSource != nil); err != nil {
			httperr.Write(w, req, fmt.Errorf("revoke pending account setup: %w", err))
			return
		}
	}
	if body.DisplayName != nil {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET display_name = ?, updated_at = ? WHERE id = ?`,
			*body.DisplayName, db.NowTimestamp(), id); err != nil {
			httperr.Write(w, req, fmt.Errorf("update account display name: %w", err))
			return
		}
	}
	if body.Email != nil {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET email = ?, updated_at = ? WHERE id = ?`,
			*body.Email, db.NowTimestamp(), id); err != nil {
			httperr.Write(w, req, fmt.Errorf("update account email: %w", err))
			return
		}
	}
	if body.Role != nil {
		// Keep sessions active. Requests reload permissions and streams revalidate them.
		before, err := h.db.ManagementState(ctx, tx)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET role = ?, updated_at = ? WHERE id = ?`,
			*body.Role, db.NowTimestamp(), id)
		if err != nil {
			httperr.Write(w, req, fmt.Errorf("update account role: %w", err))
			return
		}
		n, err := res.RowsAffected()
		if err != nil {
			httperr.Write(w, req, fmt.Errorf("count updated account roles: %w", err))
			return
		}
		if n == 0 {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		// Keep the cluster-wide ("*") role binding in sync with the primary
		// role; per-namespace bindings are left untouched.
		if err := h.db.SetClusterRoleBinding(ctx, tx, id, scope.DefaultCluster, *body.Role); err != nil {
			httperr.Write(w, req, err)
			return
		}
		// A role set through this API is set by hand: sign-in keeps it
		// (FR-010), also when the value did not change.
		if err := h.db.SetRoleSource(ctx, tx, id, db.RoleSourceManual); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !h.preserveAdmin(w, req, tx, before) {
			return
		}
	}
	if body.RoleSource != nil {
		// Back to SSO control: the role stays until the next sign-in
		// applies the rules (OD-6), so sessions are left alone.
		if err := h.db.SetRoleSource(ctx, tx, id, db.RoleSourceSSOPending); err != nil {
			httperr.Write(w, req, err)
			return
		}
	}
	if prior != nil {
		var after *primaryAssignment
		after, err = readPrimaryAssignment(ctx, tx, id)
		if err == nil {
			err = h.commitPrimary(req, tx, actor, id, http.StatusOK, "primary:assign", prior, after)
		}
	} else {
		err = tx.Commit()
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	out, err := h.fetchByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
			return
		}
		httperr.Write(w, req, err)
		return
	}
	if !panelCan(actor, "users:read") {
		writeJSON(w, map[string]any{"id": out.ID, "username": out.Username, "displayName": out.DisplayName, "email": out.Email})
		return
	}
	writeJSON(w, out)
}

type resetPasswordReq struct {
	Password string `json:"password"`
}

func (h *userHandler) resetPassword(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	var body resetPasswordReq
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if len(body.Password) < auth.MinPasswordLen {
		httperr.WriteMessage(w, req, messages.New("server.users.password_too_short", nil))
		return
	}
	if refuseTokenCaller(w, req) {
		return
	}
	hash, err := auth.HashPassword(req.Context(), body.Password)
	if err != nil {
		if auth.WriteIfPasswordBusy(w, req, err) {
			return
		}
		httperr.Write(w, req, err)
		return
	}
	// Force the target user to re-authenticate under the new credential.
	// Bumping session_epoch invalidates every session issued before this
	// reset, including one a concurrent login that verified the old password
	// is still creating; deleting the rows in the same transaction is cleanup.
	ctx := withAccountOwners(req.Context())
	req = req.WithContext(ctx)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return
	}
	if !panelCan(actor, "users:manage", "users:resetPassword") || !panelCan(actor, "users:read", "users:profile:read") {
		accountDenied(w, req)
		return
	}
	if !allowTargetChangeAs(w, req, tx, id, actor) {
		return
	}
	var local bool
	err = tx.QueryRowContext(ctx, "SELECT "+localPasswordSQL+" FROM users u WHERE u.id=?", id).Scan(&local)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("read password reset eligibility: %w", err))
		return
	}
	if !local {
		accountDenied(w, req)
		return
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET pw_hash = ?, session_epoch = session_epoch + 1, updated_at = ? WHERE id = ?`,
		hash, db.NowTimestamp(), id)
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("reset account password: %w", err))
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("count reset passwords: %w", err))
		return
	}
	if n == 0 {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err := h.sessions.DeleteForUserWith(ctx, tx, id); err != nil {
		httperr.Write(w, req, err)
		return
	}
	// SFTP keys and the SFTP password are separate credentials that
	// session_epoch does not cover.
	if err := h.sessions.DeleteSFTPCredentials(ctx, tx, id); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := tx.Commit(); err != nil {
		httperr.Write(w, req, fmt.Errorf("commit account password reset: %w", err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func userExists(ctx context.Context, q db.Reader, id int64) (bool, error) {
	var x int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, id).Scan(&x)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check account existence: %w", err)
	}
	return true, nil
}

// hasSSOLink reports whether the user signs in through an SSO provider,
// that is, has an oidc_links row.
func hasSSOLink(ctx context.Context, q db.Reader, id int64) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM oidc_links WHERE user_id = ?`, id).Scan(&n); err != nil {
		return false, fmt.Errorf("check sso link: %w", err)
	}
	return n > 0, nil
}
