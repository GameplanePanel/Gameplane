package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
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
	ctx := r.Context()
	tx, err := h.store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if _, ok := protectedAccessWriter(w, r, tx); !ok {
		return
	}
	roles, err := db.ServerRoles(ctx, tx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	grants, err := db.PublishedTemplateGrants(ctx, tx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	contributions, err := db.PublishedRoleGrants(ctx, tx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	writeJSON(w, map[string]any{"roles": roles, "actions": serveraccess.Catalog(), "templateGrants": grants, "roleTemplateGrants": contributions})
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
		if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
			return
		}
		var servers []access.Server
		partial := false
		if body.Operation == "edit" || body.Operation == "retire" {
			rt := access.RuntimeFrom(ctx)
			if rt != nil {
				servers, partial = policyInventory(ctx, rt, "")
			} else {
				partial = true
			}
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
		effective, err := roleDecisionImpact(ctx, tx, impact, servers, partial)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		token, err := policyDigest([]any{user.ID, revision, id, body.Operation, effective})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if previewOnly {
			writeJSON(w, map[string]any{"impact": effective, "preview": token})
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
		if err := commitPolicyChange(r, tx, h.auditor, user, id, http.StatusOK, body.Operation, token,
			map[string]any{"impact": effective}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		writeJSON(w, effective)
	}
}

type roleImpact struct {
	db.ServerRoleImpact
	Targets           []policyTarget `json:"targets"`
	Future            bool           `json:"future"`
	Partial           bool           `json:"partial"`
	DirectAssignments int            `json:"directAssignments"`
	CoveredServers    scopeCount     `json:"coveredServers"`
	CoveredAssignees  scopeCount     `json:"coveredAssignees"`
}

func roleDecisionImpact(ctx context.Context, q db.Reader, impact db.ServerRoleImpact, servers []access.Server, partial bool) (roleImpact, error) {
	out := roleImpact{ServerRoleImpact: impact, Targets: []policyTarget{}, Partial: partial && len(impact.References) > 0}
	var subjects []int64
	for _, ref := range impact.References {
		out.Future = out.Future || ref.ScopeRole != ""
		if ref.ScopeRole == "" && ref.UserID > 0 {
			out.DirectAssignments++
		}
		if ref.UserID > 0 {
			subjects = append(subjects, ref.UserID)
		}
	}
	slices.Sort(subjects)
	subjects = slices.Compact(subjects)
	coveredServers := make(map[[3]string]bool)
	coveredAssignees := make(map[int64]bool)
	for _, server := range servers {
		for _, id := range subjects {
			before, err := access.LoadIn(ctx, q, id, server.Target)
			if err != nil {
				return out, err
			}
			if impact.Before == nil || !before.HasServerRole(impact.Before.ID) {
				continue
			}
			targetID := server.Target
			coveredServers[[3]string{targetID.RegistrationUID, targetID.NamespaceUID, targetID.UID}] = true
			coveredAssignees[id] = true
			after, err := access.PreviewRole(ctx, q, id, server.Target, impact.After)
			if err != nil {
				return out, err
			}
			target := policyDelta(ctx, server, id, before, after)
			if len(target.Decisions) > 0 {
				out.Targets = append(out.Targets, target)
			}
		}
	}
	incomplete := partial && len(subjects) > 0
	out.CoveredServers = observed(len(coveredServers), incomplete)
	out.CoveredAssignees = observed(len(coveredAssignees), incomplete)
	return out, nil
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
