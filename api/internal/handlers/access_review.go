package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountAccessReview exposes the primary administrator's persistent reset queue.
func MountAccessReview(r chi.Router, store *db.Store, auditor *audit.Auditor, registry *kube.Registry, credentialsNamespace string) {
	h := serverRolesHandler{store, auditor}
	r.Get("/access/review", h.review)
	r.Get("/access/people/{id}", func(w http.ResponseWriter, req *http.Request) {
		h.personAccess(w, req, registry)
	})
	r.Post("/access/review/{id}/preview", h.keepRemoved(true))
	r.Put("/access/review/{id}", h.keepRemoved(false))
	observe := func(ctx context.Context, cluster string) ([]reset.Scope, error) {
		return reset.ObserveCluster(ctx, registry, credentialsNamespace, cluster)
	}
	r.Post("/access/review/{id}/returning/preview", h.returningInventory(observe, true))
	r.Put("/access/review/{id}/returning", h.returningInventory(observe, false))
}

func (h serverRolesHandler) returningInventory(observe func(context.Context, string) ([]reset.Scope, error), preview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
			return
		}
		var body struct {
			Preview string `json:"preview,omitempty"`
		}
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		id := chi.URLParam(r, "id")
		marker, err := reset.InventoryMarker(ctx, h.store.DB, id)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		live, err := observe(ctx, marker.Cluster)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		tx, err := h.store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		actor, ok := protectedAccessWriter(w, r, tx)
		if !ok {
			return
		}
		result, err := reset.InspectReturning(ctx, tx, id, live)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		token, err := policyDigest([]any{actor.ID, result})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if preview {
			writeJSON(w, map[string]any{"preview": token, "review": result, "grantsAdded": 0})
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if len(result.Items) > 0 {
			if err := reset.EnqueueReturning(ctx, tx, result); err != nil {
				writeAccessError(w, r, err)
				return
			}
			if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
				httperr.Write(w, r, err)
				return
			}
		}
		if err := commitPolicyChange(r, tx, h.auditor, actor, id, http.StatusNoContent, "returning-inventory", token,
			map[string]any{"inventory": result, "grantsAdded": 0}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func reviewItems(ctx context.Context, q db.Reader, subject int64) ([]reset.Item, error) {
	rows, err := q.QueryContext(ctx, `SELECT evidence,observed_at,disposition FROM access_reset_review WHERE disposition='pending'
	 AND (subject_id=? OR CAST(? AS BIGINT)=0) ORDER BY cluster,namespace,server_name,subject_id,id`, subject, subject)
	if err != nil {
		return nil, fmt.Errorf("list pending access reviews: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []reset.Item{}
	for rows.Next() {
		var raw string
		var item reset.Item
		var observed, status string
		if err := rows.Scan(&raw, &observed, &status); err != nil {
			return nil, fmt.Errorf("scan access review evidence: %w", err)
		}
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			return nil, fmt.Errorf("decode access review evidence: %w", err)
		}
		item.Observed, item.Disposition = observed, status
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending access reviews: %w", err)
	}
	return out, nil
}

func (h serverRolesHandler) review(w http.ResponseWriter, r *http.Request) {
	if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
		return
	}
	items, err := reviewItems(r.Context(), h.store.DB, 0)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	people := map[int64]bool{}
	var servers, scopes, unknown, observations int
	for _, item := range items {
		if item.Subject != 0 {
			people[item.Subject] = true
		}
		switch item.Source {
		case "collaborator":
			servers++
		case "supplemental":
			scopes++
		case "inventory":
			unknown++
		case "returning-observation":
			observations++
		}
	}
	writeJSON(w, map[string]any{"items": items, "people": len(people), "servers": servers, "scopes": scopes, "unknown": unknown, "observations": observations})
}

func (h serverRolesHandler) keepRemoved(preview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var body struct {
			Operation string `json:"operation"`
			Preview   string `json:"preview,omitempty"`
		}
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		if body.Operation != "keep-removed" {
			writeAccessError(w, r, db.ErrAccessChange)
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
		var raw, status string
		var revision int64
		if err := tx.QueryRowContext(ctx, `SELECT evidence,disposition,revision FROM access_reset_review CROSS JOIN access_reset_state
			WHERE access_reset_state.id=1 AND access_reset_review.id=?`, id).Scan(&raw, &status, &revision); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if status != "pending" {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		token, err := policyDigest([]any{user.ID, revision, id, raw, body.Operation})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if preview {
			writeJSON(w, map[string]any{"preview": token, "item": json.RawMessage(raw), "grantsAdded": 0})
			return
		}
		if body.Preview != token {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if err := db.ResolveReview(ctx, tx, id, user.ID, body.Operation); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
			httperr.Write(w, r, err)
			return
		}
		if err := commitPolicyChange(r, tx, h.auditor, user, id, http.StatusNoContent, body.Operation, token,
			map[string]any{"review": json.RawMessage(raw), "before": status, "after": body.Operation, "grantsAdded": 0}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h serverRolesHandler) personAccess(w http.ResponseWriter, r *http.Request, registry *kube.Registry) {
	ctx := r.Context()
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeAccessError(w, r, db.ErrAccessChange)
		return
	}
	var live map[scope.WorkloadIdentity]scope.WorkloadIdentity
	if registry != nil {
		if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
			return
		}
		rows, err := readScopeBindings(ctx, h.store.DB, scope.WorkloadIdentity{}, id)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		live = bindingTargets(ctx, registry, rows)
	}
	tx, err := h.store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("begin person access review: %w", err))
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, ok := protectedAccessWriter(w, r, tx)
	if !ok {
		return
	}
	profile, primary, err := readPersonProfile(ctx, tx, id)
	if err != nil {
		writeAccessError(w, r, err)
		return
	}
	options, err := accountEnrollmentHints(ctx, h.store, tx, actor, id)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	profile.Enrollment = options[id]
	review, err := reviewItems(ctx, tx, id)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	current, err := readScopeBindings(ctx, tx, scope.WorkloadIdentity{}, id)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	type personBinding struct {
		bindingDTO
		bindingCapabilities
		Active bool `json:"active"`
	}
	bindings := []personBinding{}
	reviewer := scopeActor{user: actor}
	for _, b := range current {
		current := live[b.identity()]
		actions, err := reviewer.bindingActions(ctx, tx, id, b.bindingDTO, current)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		bindings = append(bindings, personBinding{b.bindingDTO, actions, current.Verified() && current == b.identity()})
	}
	rows, err := tx.QueryContext(ctx, `SELECT cluster,namespace,server_name,registration_uid,namespace_uid,server_uid FROM server_access_memberships WHERE user_id=? ORDER BY cluster,namespace,server_name,server_uid`, id)
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("read person memberships: %w", err))
		return
	}
	type member struct {
		Cluster      string                  `json:"cluster"`
		Namespace    string                  `json:"namespace"`
		Name         string                  `json:"server"`
		Registration string                  `json:"registrationUid"`
		NamespaceUID string                  `json:"namespaceUid"`
		UID          string                  `json:"serverUid"`
		Assignment   access.DirectAssignment `json:"assignment"`
	}
	members := []member{}
	for rows.Next() {
		var m member
		if err = rows.Scan(&m.Cluster, &m.Namespace, &m.Name, &m.Registration, &m.NamespaceUID, &m.UID); err != nil {
			break
		}
		members = append(members, m)
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("scan person memberships: %w", err))
		return
	}
	for i, m := range members {
		members[i].Assignment, _, err = access.DirectMembership(ctx, tx, id, access.Target{RegistrationUID: m.Registration, NamespaceUID: m.NamespaceUID, UID: m.UID})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
	}
	roleNames := map[string]string{}
	rows, err = tx.QueryContext(ctx, `SELECT DISTINCT r.id,r.name FROM server_access_member_roles a
		JOIN server_access_roles r ON r.id=a.role_id AND (r.target_server_uid='' OR
		  (r.target_registration_uid=a.registration_uid AND r.target_namespace_uid=a.namespace_uid AND r.target_server_uid=a.server_uid))
		WHERE a.user_id=?`, id)
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("read person role names: %w", err))
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var roleID, roleName string
		if err := rows.Scan(&roleID, &roleName); err != nil {
			httperr.Write(w, r, fmt.Errorf("scan person role name: %w", err))
			return
		}
		roleNames[roleID] = roleName
	}
	if err := rows.Err(); err != nil {
		httperr.Write(w, r, fmt.Errorf("iterate person role names: %w", err))
		return
	}
	writeJSON(w, map[string]any{"profile": profile, "primary": primary, "bindings": bindings, "memberships": members, "roleNames": roleNames, "review": review})
}
