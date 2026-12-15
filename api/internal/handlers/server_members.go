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
	mountLocalServerRoles(r, h)
	mountInvitations(r, h)
	const members = "/servers/{name}/access/members"
	r.Get(members, h.list)
	r.Post(members+"/preview", h.change(""))
	r.Post(members+"/{user}/invitation", h.renewInvitation)
	r.Post(members, h.change("invite"))
	r.Put(members+"/{user}", h.change("edit"))
	r.Delete(members+"/{user}", h.change("remove"))
}

type memberChange struct {
	Operation  string            `json:"operation"`
	Subject    string            `json:"subject"`
	ReviewID   string            `json:"reviewId,omitempty"`
	UserID     int64             `json:"userId,omitempty"`
	NewAccount *newMemberAccount `json:"newAccount,omitempty"`
	access.DirectAssignment
	Preview string `json:"preview,omitempty"`
}

const pendingMemberReviewScope = `disposition='pending' AND source IN ('collaborator','supplemental') AND cluster=?
	AND (namespace='*' OR namespace=?) AND (server_name='' OR server_name=?)`

func pendingMemberReviews(ctx context.Context, tx db.Reader, subject int64, t access.Target) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_reset_review WHERE subject_id=? AND `+pendingMemberReviewScope,
		subject, t.Cluster, t.Namespace, t.Name).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count pending membership reviews: %w", err)
	}
	return count, nil
}

// Resolve again after reading the body or inventory, before taking the SQL
// lock. The original UID is mandatory, but the owner and template rights must
// come from the current object even when the UID has stayed the same.
func freshMemberServer(ctx context.Context, prior access.Server) (access.Server, error) {
	rt := access.RuntimeFrom(ctx)
	if rt == nil {
		return access.Server{}, db.ErrAccessConflict
	}
	t := prior.Target
	live, err := rt.Resolve(ctx, t.Cluster, t.Namespace, t.Name)
	if err != nil || targetScope(live.Target) != targetScope(t) || live.Target.UID != t.UID {
		return access.Server{}, db.ErrAccessConflict
	}
	return live, nil
}

func (h membershipHandler) list(w http.ResponseWriter, r *http.Request) {
	b, ok := access.ServerFrom(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	server, err := freshMemberServer(ctx, b.Server)
	if err != nil {
		writeAccessError(w, r, err)
		return
	}
	t := server.Target
	tx, err := h.store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("begin membership snapshot: %w", err))
		return
	}
	defer func() { _ = tx.Rollback() }()
	user, ok := primaryActor(w, r, tx)
	if !ok {
		return
	}
	b.Snapshot, err = access.LoadIn(ctx, tx, user.ID, t)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	view := access.Request{Action: "members.view", Operation: access.Projection("members.view")}
	if b.Snapshot.Decide(view, server.Gates(ctx)).Status != access.Permitted {
		accountDenied(w, r)
		return
	}
	canInvitePanelAccounts := panelCan(user, "users:lookup", "users:read") && panelCan(user, "users:invite", "users:manage")
	rows, err := tx.QueryContext(ctx, `SELECT u.id,u.username,CASE WHEN ? AND (i.issuer_id=? OR ?) AND i.user_id IS NOT NULL AND `+pendingMemberSQL+`
		THEN CASE WHEN i.email='' THEN 'manual' ELSE 'email' END ELSE '' END,
		EXISTS(SELECT 1 FROM access_reset_review WHERE subject_id=u.id AND `+pendingMemberReviewScope+`)
		FROM server_access_memberships m JOIN users u ON u.id=m.user_id LEFT JOIN member_account_invitations i ON i.user_id=m.user_id AND i.registration_uid=m.registration_uid
		AND i.namespace_uid=m.namespace_uid AND i.server_uid=m.server_uid WHERE m.registration_uid=? AND m.namespace_uid=? AND m.server_uid=? ORDER BY u.username,u.id`,
		canInvitePanelAccounts, b.Snapshot.UserID, b.Snapshot.PrimaryAdmin, assignedServersOnly, t.Cluster, t.Namespace, t.Name, t.RegistrationUID, t.NamespaceUID, t.UID)
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("list server memberships: %w", err))
		return
	}
	type member struct {
		ID         int64                    `json:"userId"`
		Username   string                   `json:"username"`
		Assignment *access.DirectAssignment `json:"assignment,omitempty"`
		Enrollment string                   `json:"enrollment,omitempty"`
		Editable   bool                     `json:"editable"`
	}
	out := []member{}
	for rows.Next() {
		var m member
		var pending bool
		if err = rows.Scan(&m.ID, &m.Username, &m.Enrollment, &pending); err != nil {
			break
		}
		m.Editable = b.Snapshot.PrimaryAdmin || (m.ID != b.Snapshot.UserID && !pending)
		out = append(out, m)
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("iterate server memberships: %w", err))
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
		canTransfer := b.Snapshot.CanTransfer(rights)
		if b.Snapshot.PrimaryAdmin || canTransfer {
			out[i].Assignment = &a
		}
		out[i].Editable = out[i].Editable && b.Snapshot.CanRemove(rights)
		if !out[i].Editable || !canTransfer {
			out[i].Enrollment = ""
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
		var enrollmentCfg enrollmentConfig
		if body.NewAccount != nil {
			if r.Header.Get("X-Gameplane-Server-UID") != b.Server.Target.UID {
				writeAccessError(w, r, db.ErrAccessConflict)
				return
			}
			if body.Operation != "invite" || body.Subject == "" || body.UserID != 0 || body.ReviewID != "" {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			enrollmentCfg = memberEnrollmentConfig()
			if enrollmentCfg.loginURL != "" && !auth.NewRegistry(h.store, nil, nil, "", nil).LocalEnabled(ctx) {
				enrollmentCfg = enrollmentConfig{}
			}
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
		server, err := freshMemberServer(ctx, b.Server)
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
		t := server.Target
		actor, gates, ok := checkMemberOperation(w, r, tx, u.ID, server, body.Operation)
		if !ok {
			return
		}
		enrollment, ok := h.resolveMemberSubject(w, r, tx, t, body, enrollmentCfg)
		if !ok {
			return
		}
		subject := enrollment.UserID
		var impact memberImpact
		if enrollment.Status == "new" {
			impact, ok = checkNewMemberChange(w, r, tx, t, actor, gates, body, body.NewAccount.Role)
		} else {
			impact, ok = checkMemberChange(w, r, tx, u.ID, subject, t, actor, gates, body)
		}
		if !ok {
			return
		}
		before, changes, pending := impact.Before, impact.Changes, impact.Pending
		var revision int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&revision); err != nil {
			writeAccessError(w, r, fmt.Errorf("read membership policy revision: %w", err))
			return
		}
		token, err := policyDigest([]any{u.ID, subject, body.Subject, body.NewAccount, t, server.Object.GetGeneration(), revision,
			before, body.DirectAssignment, body.Operation, changes, pending, body.ReviewID})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if operation == "" {
			if !actor.PrimaryAdmin {
				changes = access.DelegatePreview(actor, changes)
			}
			result := map[string]any{"uid": t.UID, "before": before, "after": body.DirectAssignment, "decisions": changes, "preview": token}
			if body.NewAccount != nil {
				w.Header().Set("Cache-Control", "no-store")
				result["account"] = enrollment
			}
			writeJSON(w, result)
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		createdAccount := enrollment.Status == "new"
		if createdAccount {
			enrollment, ok = h.createMemberAccount(w, r, tx, u.ID, t, body, enrollmentCfg)
			if !ok {
				return
			}
			subject = enrollment.UserID
		}
		if err := saveMember(ctx, tx, t, subject, body); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if err := db.ResolveReview(ctx, tx, body.ReviewID, u.ID, "assigned"); err != nil {
			writeAccessError(w, r, err)
			return
		}
		audit.AttributeServer(ctx, targetScope(t), "members."+body.Operation, t.Name, t.UID)
		status := http.StatusNoContent
		if body.NewAccount != nil {
			status = http.StatusOK
		}
		if err := commitPolicyChange(r, tx, h.auditor, u, t.UID, status, body.Operation, token, map[string]any{
			"subjectId": subject, "scope": targetScope(t), "serverUid": t.UID, "before": before, "after": body.DirectAssignment,
			"reviewId": body.ReviewID, "decisions": changes, "createdAccount": createdAccount,
		}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		if body.NewAccount != nil {
			enrollment.deliver(ctx, h.store, enrollmentCfg, body.Subject)
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, map[string]any{"account": enrollment})
			return
		}
		w.WriteHeader(status)
	}
}

type memberImpact struct {
	Before  access.DirectAssignment
	Changes []access.Change
	Pending int
}

func checkMemberOperation(w http.ResponseWriter, r *http.Request, tx *sql.Tx, userID int64, server access.Server, operation string) (access.Snapshot, access.Gates, bool) {
	if !panelBrowser(w, r, tx) {
		return access.Snapshot{}, access.Gates{}, false
	}
	ctx := r.Context()
	actor, err := access.LoadIn(ctx, tx, userID, server.Target)
	if err != nil {
		httperr.Write(w, r, err)
		return actor, access.Gates{}, false
	}
	key := "members." + operation
	gates := memberGates(ctx, server)
	if actor.Decide(access.Request{Action: key, Operation: access.Projection(key)}, gates).Status != access.Permitted {
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
		return actor, access.Gates{}, false
	}
	return actor, gates, true
}

func memberGates(ctx context.Context, server access.Server) access.Gates {
	gates := server.Gates(ctx)
	resolve := gates.Resolve
	// This handler enforces the complete delegation and review check below.
	gates.Resolve = func(req access.Request, a sa.Action) ([]access.Request, bool) {
		if a.Check == "delegation-ceiling-and-pending-review" {
			return nil, true
		}
		return resolve(req, a)
	}
	return gates
}

func checkNewMemberChange(w http.ResponseWriter, r *http.Request, tx *sql.Tx, t access.Target, actor access.Snapshot, gates access.Gates, body memberChange, role string) (memberImpact, bool) {
	ctx := r.Context()
	rights, err := access.TransferSet(ctx, tx, t, body.DirectAssignment, nil)
	if err != nil {
		writeAccessError(w, r, err)
		return memberImpact{}, false
	}
	if !actor.CurrentSelections(nil, body.Grants) || !actor.CanTransfer(rights) {
		return memberImpact{}, accountDenied(w, r)
	}
	changes, err := access.PreviewNewServerMembership(ctx, tx, t, role, body.DirectAssignment, gates)
	if err != nil {
		writeAccessError(w, r, err)
		return memberImpact{}, false
	}
	for i := range changes {
		nameInvitedSource(&changes[i].After, body.Subject)
	}
	return memberImpact{Changes: changes}, true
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
	if !actor.CurrentSelections(before.Grants, body.Grants) {
		return memberImpact{}, accountDenied(w, r)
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
	pending, err := pendingMemberReviews(ctx, tx, subject, t)
	if err != nil {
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
	// Only the initial assignment belongs to the freshly issued link. A later
	// assignment or edit must not be redeemable using a former issuer's link.
	if _, err := tx.ExecContext(ctx, `UPDATE member_account_invitations SET token_hash=NULL, expires_at=0
		WHERE user_id=? AND EXISTS (SELECT 1 FROM server_access_memberships WHERE user_id=?)`, subject, subject); err != nil {
		return fmt.Errorf("invalidate prior member setup link: %w", err)
	}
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
			return fmt.Errorf("encode membership grants: %w", err)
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
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
		return fmt.Errorf("advance membership revision: %w", err)
	}
	return nil
}
