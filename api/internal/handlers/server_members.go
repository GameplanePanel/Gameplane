package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type membershipHandler struct {
	store   *db.Store
	auditor *audit.Auditor
}

// MountServerMembers manages one direct assignment on the UID bound by middleware.
func MountServerMembers(r chi.Router, store *db.Store, auditor *audit.Auditor) {
	h := membershipHandler{store, auditor}
	mountInvitations(r, h)
	const members = "/servers/{name}/access/members"
	r.Get(members, h.list)
	r.Post(members+"/preview", h.change(""))
	r.Post(members, h.change("invite"))
	r.Put(members+"/{user}", h.change("edit"))
	r.Delete(members+"/{user}", h.change("remove"))
}

type memberChange struct {
	Operation string `json:"operation"`
	Subject   string `json:"subject"`
	ReviewID  string `json:"reviewId,omitempty"`
	UserID    int64  `json:"userId,omitempty"`
	access.DirectAssignment
	Preview string `json:"preview,omitempty"`
}

func (h membershipHandler) list(w http.ResponseWriter, r *http.Request) {
	b, ok := access.ServerFrom(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	t := b.Server.Target
	view := access.Request{Action: "members.view", Operation: access.Projection("members.view")}
	if b.Snapshot.Decide(view, b.Server.Gates(ctx)).Status != access.Permitted {
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
		return
	}
	tx, err := h.store.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT u.id,u.username FROM server_access_memberships m JOIN users u ON u.id=m.user_id WHERE registration_uid=? AND namespace_uid=? AND server_uid=? ORDER BY u.username,u.id`, t.RegistrationUID, t.NamespaceUID, t.UID)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	type member struct {
		ID         int64                    `json:"userId"`
		Username   string                   `json:"username"`
		Assignment *access.DirectAssignment `json:"assignment,omitempty"`
	}
	out := []member{}
	for rows.Next() {
		var m member
		if err = rows.Scan(&m.ID, &m.Username); err != nil {
			break
		}
		out = append(out, m)
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	for i := range out {
		a, _, err := access.DirectMembership(ctx, tx, out[i].ID, t)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		rights, err := access.TransferSet(ctx, tx, t, a, a.RoleIDs)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		if b.Snapshot.PrimaryAdmin || b.Snapshot.CanTransfer(rights) {
			out[i].Assignment = &a
		}
	}
	writeJSON(w, out)
}

func (h membershipHandler) change(operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		b, ok := access.ServerFrom(ctx)
		u := auth.UserFromContext(ctx)
		if !ok || u == nil {
			http.NotFound(w, r)
			return
		}
		var body memberChange
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		if operation != "" && body.Operation != operation {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		switch body.Operation {
		case "invite", "edit":
			if (len(body.RoleIDs) == 0) == (len(body.Grants) == 0) {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
		case "remove":
			if len(body.RoleIDs)+len(body.Grants) != 0 {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
		default:
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		if param := chi.URLParam(r, "user"); param != "" {
			id, err := strconv.ParseInt(param, 10, 64)
			if err != nil || id <= 0 || (body.UserID != 0 && body.UserID != id) {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			body.UserID = id
		}
		tx, err := h.store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		t := b.Server.Target
		actor, gates, ok := checkMemberOperation(w, r, tx, u.ID, b.Server, body.Operation)
		if !ok {
			return
		}
		var subject int64
		if body.UserID > 0 && body.Subject == "" {
			err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id=?", body.UserID).Scan(&subject)
		} else if body.UserID == 0 && body.Subject != "" {
			err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username=?", body.Subject).Scan(&subject)
		} else {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		impact, ok := checkMemberChange(w, r, tx, u.ID, subject, t, actor, gates, body)
		if !ok {
			return
		}
		before, changes, pending := impact.Before, impact.Changes, impact.Pending
		var revision int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&revision); err != nil {
			writeAccessError(w, r, err)
			return
		}
		token, err := policyDigest([]any{u.ID, subject, t.UID, t.NamespaceUID, t.RegistrationUID, t.Template, t.OwnerID, b.Server.Object.GetResourceVersion(), revision,
			before, body.DirectAssignment, body.Operation, changes, pending, body.ReviewID})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if operation == "" {
			if !actor.PrimaryAdmin {
				changes = access.DelegatePreview(actor, changes)
			}
			writeJSON(w, map[string]any{"uid": t.UID, "before": before, "after": body.DirectAssignment, "decisions": changes, "preview": token})
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if err := saveMember(ctx, tx, t, subject, body); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if err := db.ResolveReview(ctx, tx, body.ReviewID, u.ID, "assigned"); err != nil {
			writeAccessError(w, r, err)
			return
		}
		delta, err := json.Marshal(map[string]any{"subject": subject, "before": before, "after": body.DirectAssignment, "reviewId": body.ReviewID})
		if err == nil {
			err = h.auditor.AppendChangeTx(ctx, tx, audit.Event{Actor: u.Username, Method: r.Method, Path: r.URL.Path, Target: t.UID, Status: http.StatusNoContent, Reason: string(delta)})
		}
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if err := tx.Commit(); err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

type memberImpact struct {
	Before  access.DirectAssignment
	Changes []access.Change
	Pending int
}

func checkMemberOperation(w http.ResponseWriter, r *http.Request, tx *sql.Tx, userID int64, server access.Server, operation string) (access.Snapshot, access.Gates, bool) {
	ctx := r.Context()
	actor, err := access.LoadIn(ctx, tx, userID, server.Target)
	if err != nil {
		httperr.Write(w, r, err)
		return actor, access.Gates{}, false
	}
	key := "members." + operation
	gates := server.Gates(ctx)
	resolve := gates.Resolve
	// This handler enforces the complete delegation and review check below.
	gates.Resolve = func(req access.Request, a sa.Action) ([]access.Request, bool) {
		if a.Check == "delegation-ceiling-and-pending-review" {
			return nil, true
		}
		return resolve(req, a)
	}
	if actor.Decide(access.Request{Action: key, Operation: access.Projection(key)}, gates).Status != access.Permitted {
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
		return actor, access.Gates{}, false
	}
	return actor, gates, true
}

func checkMemberChange(w http.ResponseWriter, r *http.Request, tx *sql.Tx, userID, subject int64, t access.Target, actor access.Snapshot, gates access.Gates, body memberChange) (memberImpact, bool) {
	ctx := r.Context()
	if userID == subject && !actor.PrimaryAdmin {
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
		return memberImpact{}, false
	}
	before, found, err := access.DirectMembership(ctx, tx, subject, t)
	if err != nil {
		httperr.Write(w, r, err)
		return memberImpact{}, false
	}
	if found == (body.Operation == "invite") {
		writeAccessError(w, r, db.ErrAccessConflict)
		return memberImpact{}, false
	}
	// Both the existing superior assignment and the entire replacement
	// are checked. Unavailable actions are still checked at their ceiling.
	for i, a := range []access.DirectAssignment{before, body.DirectAssignment} {
		rights, err := access.TransferSet(ctx, tx, t, a, before.RoleIDs)
		if err != nil {
			writeAccessError(w, r, err)
			return memberImpact{}, false
		}
		check := actor.CanTransfer
		if i == 0 {
			check = actor.CanRemove
		}
		if !check(rights) {
			httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
			return memberImpact{}, false
		}
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_reset_review WHERE disposition='pending' AND source IN ('collaborator','supplemental') AND subject_id=? AND cluster=? AND
		(namespace='*' OR namespace=?) AND (server_name='' OR server_name=?)`, subject, t.Cluster, t.Namespace, t.Name).Scan(&pending); err != nil {
		httperr.Write(w, r, err)
		return memberImpact{}, false
	}
	if pending != 0 && !actor.PrimaryAdmin {
		writeAccessError(w, r, db.ErrPendingAccessReview)
		return memberImpact{}, false
	}
	if body.ReviewID != "" && body.Operation == "remove" {
		writeAccessError(w, r, db.ErrAccessChange)
		return memberImpact{}, false
	}
	if err := db.CheckReplacement(ctx, tx, body.ReviewID, userID, subject, "collaborator", t.RegistrationUID, t.NamespaceUID, t.UID); err != nil {
		writeAccessError(w, r, err)
		return memberImpact{}, false
	}
	old, err := access.LoadIn(ctx, tx, subject, t)
	if err != nil {
		httperr.Write(w, r, err)
		return memberImpact{}, false
	}
	after, err := access.LoadWithMembership(ctx, tx, subject, t, body.DirectAssignment)
	if err != nil {
		writeAccessError(w, r, err)
		return memberImpact{}, false
	}
	changes := access.Preview(old, after, access.PreviewRequests(old, after), gates)
	return memberImpact{before, changes, pending}, true
}

func saveMember(ctx context.Context, tx *sql.Tx, t access.Target, subject int64, body memberChange) error {
	args := []any{subject, t.RegistrationUID, t.NamespaceUID, t.UID}
	for _, stmt := range []string{
		"DELETE FROM server_access_member_roles WHERE user_id=? AND registration_uid=? AND namespace_uid=? AND server_uid=?",
		"DELETE FROM server_access_memberships WHERE user_id=? AND registration_uid=? AND namespace_uid=? AND server_uid=?",
	} {
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return fmt.Errorf("remove former assignment: %w", err)
		}
	}
	if body.Operation != "remove" {
		raw, err := json.Marshal(body.Grants)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,?,?,?,?,?,?,?)`, subject, t.RegistrationUID, t.NamespaceUID, t.UID, t.Cluster, t.Namespace, t.Name, string(raw)); err != nil {
			return fmt.Errorf("store assignment: %w", err)
		}
		for _, role := range body.RoleIDs {
			if _, err := tx.ExecContext(ctx, "INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES (?,?,?,?,?)", append(slices.Clone(args), role)...); err != nil {
				return fmt.Errorf("store role reference: %w", err)
			}
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1")
	return err
}
