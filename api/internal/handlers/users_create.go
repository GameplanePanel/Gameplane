package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type createUserReq struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	Role        string `json:"role"`
}

func (h *userHandler) create(w http.ResponseWriter, req *http.Request) {
	if refuseTokenCaller(w, req) {
		return
	}
	var body createUserReq
	if !decodeManualAccount(req.Body, &body) {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	hash, ok := validateManualAccount(w, req, body)
	if !ok {
		return
	}
	tx, err := h.db.BeginUserManagement(req.Context())
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if !authorizeManualAccount(w, req, tx, body) {
		return
	}
	account, err := h.insertManualAccount(req.Context(), tx, body, hash)
	cfg := memberEnrollmentConfig()
	if err == nil && hash == "" {
		account.Setup, ok = (membershipHandler{h.db, h.auditor}).startAccountSetup(w, req, tx, account, nil, cfg)
		if !ok {
			return
		}
	}
	if err == nil {
		var after *primaryAssignment
		after, err = readPrimaryAssignment(req.Context(), tx, account.ID)
		if err == nil {
			err = h.commitPrimary(req, tx, auth.UserFromContext(req.Context()), account.ID, http.StatusOK, "primary:create", nil, after)
		}
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if account.Setup != nil {
		account.Setup.deliver(req.Context(), h.db, cfg, account.Username)
		w.Header().Set("Cache-Control", "no-store")
	}
	writeJSON(w, account)
}

func validateManualAccount(w http.ResponseWriter, req *http.Request, body createUserReq) (string, bool) {
	if !identifierRE.MatchString(body.Username) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_username", nil))
		return "", false
	}
	if body.Email != "" && !bareEmail(body.Email) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_email", nil))
		return "", false
	}
	var hash string
	if body.Password != "" {
		if len(body.Password) < auth.MinPasswordLen {
			httperr.WriteMessage(w, req, messages.New("server.users.password_too_short", nil))
			return "", false
		}
		h2, err := auth.HashPassword(req.Context(), body.Password)
		if err != nil {
			if auth.WriteIfPasswordBusy(w, req, err) {
				return "", false
			}
			httperr.Write(w, req, err)
			return "", false
		}
		hash = h2
	}
	return hash, true
}

func authorizeManualAccount(w http.ResponseWriter, req *http.Request, tx *sql.Tx, body createUserReq) bool {
	actor, allowed := primaryActor(w, req, tx)
	if !allowed {
		return false
	}
	if !manualAccountDuties(actor, body.Role, body.Password != "") {
		return accountDenied(w, req)
	}
	if ok, err := (db.Roles{Reader: tx}).PanelRoleExists(req.Context(), body.Role); err != nil {
		httperr.Write(w, req, err)
		return false
	} else if !ok {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_role", nil))
		return false
	}
	if !panelRoleWithinCeiling(w, req, tx, body.Role, actor) {
		return false
	}
	return true
}

func (h *userHandler) insertManualAccount(ctx context.Context, tx *sql.Tx, body createUserReq, hash string) (userDTO, error) {
	// RETURNING id instead of LastInsertId: pgx's database/sql driver has
	// no LastInsertId, and both SQLite and Postgres support RETURNING.
	var id int64
	var createdAt string
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO users(username, display_name, email, role, pw_hash) VALUES (?, ?, ?, ?, ?) RETURNING id, created_at`,
		body.Username, body.DisplayName, body.Email, body.Role, nullable(hash),
	).Scan(&id, &createdAt); err != nil {
		return userDTO{}, fmt.Errorf("insert manual account: %w", err)
	}
	// Mirror the primary role into a cluster-wide ("*") role binding so
	// RBAC resolves the new user's permissions. Without this the user has
	// no effective permissions at all.
	if err := h.db.SetClusterRoleBinding(ctx, tx, id, scope.DefaultCluster, body.Role); err != nil {
		return userDTO{}, fmt.Errorf("set manual account primary role: %w", err)
	}
	provider := "pending"
	if hash != "" {
		provider = "local"
	}
	return userDTO{
		ID: id, Username: body.Username, DisplayName: body.DisplayName,
		Email: body.Email, Role: body.Role, Provider: provider,
		RoleSource: db.RoleSourceManual,
		CreatedAt:  db.NormalizeTimestamp(createdAt),
	}, nil
}
