package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

func accountMutationDuty(actor *auth.User) bool {
	return panelCan(actor, "users:manage", "users:edit", "users:assignRole", "users:disable", "users:enable", "users:delete", "users:resetPassword", "userTokens:revoke", "userSftp:revokeKey", "userSftp:revokePassword")
}

func credentialEditability(req *http.Request, reader db.Reader, subject int64, result map[string]any, duties ...string) error {
	actor := auth.UserFromContext(req.Context())
	if !panelCan(actor, duties...) {
		return nil
	}
	editable, err := accountTargetEditable(req.Context(), reader, subject, actor)
	if err != nil {
		return err
	}
	result["editable"] = editable
	return nil
}

// profile returns the account-level projection needed for a help-desk change.
func (h *userHandler) profile(w http.ResponseWriter, req *http.Request) {
	if !panelCan(auth.UserFromContext(req.Context()), "users:profile:read", "users:read") {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	var username, displayName, email, role string
	var suspended, local int
	err = h.db.DB.QueryRowContext(req.Context(), `
		SELECT username, COALESCE(display_name, ''), COALESCE(email, ''), suspended, CASE WHEN pw_hash IS NOT NULL AND pw_hash<>'' THEN 1 ELSE 0 END, role FROM users WHERE id = ?`, id).
		Scan(&username, &displayName, &email, &suspended, &local, &role)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	out := map[string]any{"id": id, "username": username, "displayName": displayName, "email": email, "suspended": suspended != 0}
	actor := auth.UserFromContext(req.Context())
	if accountMutationDuty(actor) {
		editable, err := accountTargetEditable(req.Context(), h.db.DB, id, actor)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		out["editable"] = editable
	}
	if panelCan(actor, "users:assignRole", "users:manage") && panelCan(actor, "roles:read") {
		out["primaryRole"] = role
	}
	if panelCan(actor, "users:manage", "users:resetPassword") {
		out["localCredential"] = local != 0
	}
	if suspended == 0 && local == 0 {
		options, err := accountEnrollmentHints(req.Context(), h.db, h.db.DB, actor, id)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if mode := options[id]; mode != "" {
			out["enrollment"] = mode
		}
	}
	writeJSON(w, out)
}

func (h *userHandler) preserveAdmin(w http.ResponseWriter, req *http.Request, tx *sql.Tx, before db.ManagementState) bool {
	err := h.db.PreserveManagement(req.Context(), tx, before)
	if errors.Is(err, db.ErrLastPrimaryAdmin) || errors.Is(err, db.ErrLastUsableManager) {
		httperr.WriteCode(w, req, http.StatusConflict, err)
	} else if err != nil {
		httperr.Write(w, req, err)
	}
	return err == nil
}

func (h *userHandler) setSuspended(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
		if err != nil {
			httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
			return
		}
		ctx := withAccountOwners(req.Context())
		caller := auth.UserFromContext(ctx)
		if caller == nil {
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		tx, err := h.db.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		perms, err := auth.LoadPrimaryPerms(ctx, tx, caller.ID)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		actor := &auth.User{ID: caller.ID, Perms: perms}
		req = req.WithContext(auth.WithUser(ctx, actor))
		key, state := "users:enable", 0
		if suspend {
			key, state = "users:disable", 1
		}
		if !panelCan(actor, key) || !panelCan(actor, "users:profile:read", "users:read") {
			httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
			return
		}
		if suspend && caller.ID == id {
			accountDenied(w, req)
			return
		}
		if !allowTargetChange(w, req, tx, id) {
			return
		}
		var oldState int
		err = tx.QueryRowContext(ctx, "SELECT suspended FROM users WHERE id = ?", id).Scan(&oldState)
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
			return
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if oldState == state {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if suspend {
			roles := db.Roles{Reader: tx}
			manages, err := roles.UserManagesUsers(ctx, id)
			if err != nil {
				httperr.Write(w, req, err)
				return
			}
			if manages {
				count, err := roles.UserManagerCount(ctx)
				if err != nil {
					httperr.Write(w, req, err)
					return
				}
				if count <= 1 {
					httperr.WriteCode(w, req, http.StatusConflict, errors.New("the last user manager cannot be disabled"))
					return
				}
			}
		}
		before, err := h.db.ManagementState(ctx, tx)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		// Each real transition advances the epoch. A credential presented
		// while the account was suspended cannot become valid on re-enable.
		if _, err := tx.ExecContext(ctx, `
			UPDATE users SET suspended = ?, session_epoch = session_epoch + 1, updated_at = ? WHERE id = ?`, state, db.NowTimestamp(), id); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if suspend {
			// Suspending either party cancels the secret even after re-enable.
			if _, err := tx.ExecContext(ctx, `UPDATE member_account_invitations SET token_hash=NULL,expires_at=0
				WHERE user_id=? OR issuer_id=? OR token_issuer_id=?`, id, id, id); err != nil {
				httperr.Write(w, req, err)
				return
			}
		}
		if !h.preserveAdmin(w, req, tx, before) {
			return
		}
		if err := h.sessions.DeleteForUserWith(ctx, tx, id); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if err := tx.Commit(); err != nil {
			httperr.Write(w, req, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
