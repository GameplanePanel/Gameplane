package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// MountServerRoles mounts the primary panel admin's editable role library.
func MountServerRoles(r chi.Router, store *db.Store, auditor *audit.Auditor) {
	h := serverRolesHandler{store: store, auditor: auditor}
	r.Get("/access/roles", h.library)
	r.Post("/access/roles/{id}/preview", h.change(true))
	r.Put("/access/roles/{id}", h.change(false))
}

type serverRolesHandler struct {
	store   *db.Store
	auditor *audit.Auditor
}

func protectedAccessWriter(w http.ResponseWriter, r *http.Request, q db.Reader) (*auth.User, bool) {
	u := auth.UserFromContext(r.Context())
	if u != nil && u.IsPrimaryAdmin() {
		ok, err := db.IsPrimaryPanelAdmin(r.Context(), q, u.ID)
		if err != nil {
			httperr.Write(w, r, err)
			return nil, false
		}
		if ok {
			return u, true
		}
	}
	httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
	return nil, false
}

func (h serverRolesHandler) library(w http.ResponseWriter, r *http.Request) {
	if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
		return
	}
	roles, err := db.ServerRoles(r.Context(), h.store.DB)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	writeJSON(w, map[string]any{"roles": roles, "actions": serveraccess.Catalog()})
}

// decodeAccessRequest enforces the same payload boundary for preview and save.
func decodeAccessRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err == nil && errors.Is(dec.Decode(new(any)), io.EOF) {
		return true
	}
	httperr.WriteMessage(w, r, messages.New("server.bad_request", nil))
	return false
}

func (h serverRolesHandler) change(previewOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var body struct {
			db.ServerRoleChange
			Preview string `json:"preview,omitempty"`
		}
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		tx, err := h.store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		user, ok := protectedAccessWriter(w, r, tx)
		if !ok {
			return
		}
		id := chi.URLParam(r, "id")
		impact, err := db.PreviewServerRole(ctx, tx, id, body.ServerRoleChange)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		var revision int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE active=1 AND id=1").Scan(&revision); err != nil {
			writeAccessError(w, r, err)
			return
		}
		token, err := policyDigest([]any{user.ID, revision, id, body.Operation, impact})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if previewOnly {
			writeJSON(w, map[string]any{"impact": impact, "preview": token})
			return
		}
		if body.Preview != token {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if err := db.WriteServerRole(ctx, tx, impact); err != nil {
			writeAccessError(w, r, err)
			return
		}
		delta, err := json.Marshal(map[string]any{"before": impact.Before, "after": impact.After})
		if err == nil {
			err = h.auditor.AppendChangeTx(ctx, tx, audit.Event{Actor: user.Username, Method: r.Method,
				Path: r.URL.Path, Target: id, Status: http.StatusOK, Reason: string(delta)})
		}
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if err := tx.Commit(); err != nil {
			httperr.Write(w, r, err)
			return
		}
		writeJSON(w, impact)
	}
}

func writeAccessError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, db.ErrAccessChange):
		httperr.WriteMessage(w, r, messages.New("server.bad_request", nil))
	case errors.Is(err, db.ErrAccessConflict):
		http.Error(w, "access changed or is still referenced", http.StatusConflict)
	case errors.Is(err, sql.ErrNoRows):
		http.NotFound(w, r)
	case errors.Is(err, db.ErrPendingAccessReview):
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
	default:
		httperr.Write(w, r, err)
	}
}
