package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
)

func manualAccountDuties(actor *auth.User, role string, withPassword bool) bool {
	duty := "users:invite"
	if withPassword {
		duty = "users:create"
	}
	return actor != nil && panelCan(actor, duty, "users:manage") && panelCan(actor, "users:lookup", "users:read") &&
		(role == assignedServersOnly || panelCan(actor, "users:assignRole", "users:manage") && panelCan(actor, "roles:read"))
}

func (h *userHandler) invitationOptions(w http.ResponseWriter, r *http.Request) {
	if refuseTokenCaller(w, r) {
		return
	}
	actor := auth.UserFromContext(r.Context())
	if !manualAccountDuties(actor, assignedServersOnly, false) {
		accountDenied(w, r)
		return
	}
	cfg := memberEnrollmentConfig()
	local := cfg.loginURL != "" && auth.NewRegistry(h.db, nil, nil, "", nil).LocalEnabled(r.Context())
	writeJSON(w, map[string]bool{
		"setupLinks":   local && panelCan(actor, "users:create", "users:manage"),
		"emailInvites": local && cfg.smtp != nil,
	})
}

// Return only the delivery mode, never credentials or server details. The
// renewal route independently verifies the complete live workload scope.
func accountEnrollmentHints(ctx context.Context, store *db.Store, q db.Reader, actor *auth.User, subject int64) (map[int64]string, error) {
	if !isPanelSession(ctx) {
		return nil, nil
	}
	cfg := memberEnrollmentConfig()
	if cfg.loginURL == "" || !manualAccountDuties(actor, assignedServersOnly, false) {
		return nil, nil
	}
	enabled, _, err := store.EnabledSignIns(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read invitation delivery policy: %w", err)
	}
	if !enabled {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT i.user_id,COALESCE(i.issuer_id,0),i.email,i.primary_role
		FROM member_account_invitations i JOIN users u ON u.id=i.user_id
		WHERE i.targets IS NOT NULL AND (i.user_id=? OR ?) AND (i.issuer_id=? OR ?)
		AND NOT EXISTS(SELECT 1 FROM user_role_bindings b WHERE b.user_id=u.id AND b.binding_kind='workload')
		AND `+pendingAccountSQL, subject, subject == 0, actor.ID, actor.IsPrimaryAdmin())
	if err != nil {
		return nil, fmt.Errorf("read account setup options: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var invitations []pendingSetup
	for rows.Next() {
		var p pendingSetup
		if err := rows.Scan(&p.subject, &p.issuer, &p.email, &p.role); err != nil {
			return nil, fmt.Errorf("scan account setup option: %w", err)
		}
		invitations = append(invitations, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate account setup options: %w", err)
	}
	out := make(map[int64]string)
	for _, p := range invitations {
		ok, err := p.panelAllowed(ctx, q, actor)
		if err != nil {
			return nil, fmt.Errorf("check account setup authority: %w", err)
		}
		if ok && p.email == "" {
			out[p.subject] = "manual"
		} else if ok && cfg.smtp != nil {
			out[p.subject] = "email"
		}
	}
	return out, nil
}

// A general invitation can select no servers, one server, or several
// independently verified UIDs. Never infer its targets from later grants.
type setupTarget struct {
	scope.WorkloadIdentity
	Name string `json:"name"`
	UID  string `json:"uid"`
}

func (h membershipHandler) startAccountSetup(w http.ResponseWriter, r *http.Request, tx *sql.Tx, subject userDTO, servers []access.Server, cfg enrollmentConfig) (*memberEnrollment, bool) {
	selected := make([]setupTarget, len(servers))
	for i, srv := range servers {
		t := srv.Target
		selected[i] = setupTarget{WorkloadIdentity: targetScope(t), Name: t.Name, UID: t.UID}
	}
	raw, err := json.Marshal(selected)
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("encode invitation targets: %w", err))
		return nil, false
	}
	actor := auth.UserFromContext(r.Context())
	_, err = tx.ExecContext(r.Context(), `INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,primary_role,targets)
		SELECT id,?,'','','',email,session_epoch,role,? FROM users WHERE id=?`, actor.ID, string(raw), subject.ID)
	if err != nil {
		writeAccessError(w, r, fmt.Errorf("record account invitation: %w", err))
		return nil, false
	}
	e, ok := h.issueMemberSetup(w, r, tx, access.Target{}, subject.ID, subject.Email, cfg)
	return &e, ok
}

// Keep the original inviter separate from the actor who issued the current
// credential. A protected administrator can renew an invitation for a delegate.
type pendingSetup struct {
	subject, issuer, tokenIssuer int64
	username, email, role        string
	single                       setupTarget
	targets                      sql.NullString
}

func readPendingSetup(ctx context.Context, q db.Reader, subject int64, digest string) (pendingSetup, error) {
	const selectPending = `SELECT i.user_id,COALESCE(i.issuer_id,0),COALESCE(i.token_issuer_id,i.issuer_id,0),u.username,i.email,i.primary_role,
		COALESCE(m.cluster,''),i.registration_uid,COALESCE(m.namespace,''),i.namespace_uid,COALESCE(m.server_name,''),i.server_uid,i.targets
		FROM member_account_invitations i JOIN users u ON u.id=i.user_id
		LEFT JOIN server_access_memberships m ON i.targets IS NULL AND m.user_id=i.user_id AND m.registration_uid=i.registration_uid
			AND m.namespace_uid=i.namespace_uid AND m.server_uid=i.server_uid
		WHERE ` + pendingAccountSQL
	var row *sql.Row
	if digest == "" {
		row = q.QueryRowContext(ctx, selectPending+" AND i.user_id=?", subject)
	} else {
		row = q.QueryRowContext(ctx, selectPending+" AND i.token_hash=? AND i.expires_at>?", digest, time.Now().Unix())
	}
	var p pendingSetup
	s := &p.single
	err := row.Scan(&p.subject, &p.issuer, &p.tokenIssuer, &p.username, &p.email, &p.role,
		&s.Cluster, &s.RegistrationUID, &s.Namespace, &s.NamespaceUID, &s.Name, &s.UID, &p.targets)
	if err != nil {
		return pendingSetup{}, fmt.Errorf("read pending account setup: %w", err)
	}
	return p, nil
}

// Pin the reviewed placements before taking the management lock. Authority
// is evaluated on the current objects inside the activation transaction.
func (p pendingSetup) resolve(ctx context.Context, rt *access.Runtime) ([]memberTarget, bool) {
	selected := []setupTarget{p.single}
	if p.targets.Valid {
		selected = nil
		if p.single != (setupTarget{}) || json.Unmarshal([]byte(p.targets.String), &selected) != nil || selected == nil || len(selected) > 64 {
			return nil, false
		}
	} else if p.role != assignedServersOnly {
		return nil, false
	}
	seen := make(map[[3]string]bool, len(selected))
	servers := make([]memberTarget, len(selected))
	for i, pin := range selected {
		key := [3]string{pin.RegistrationUID, pin.NamespaceUID, pin.UID}
		if rt == nil || rt.Registry == nil || !pin.Verified() || !scope.Allowed(pin.Namespace) || pin.Name == "" || pin.UID == "" || seen[key] {
			return nil, false
		}
		server, ok := pinMemberTarget(ctx, rt, pin.Cluster, pin.Namespace, pin.Name, pin.UID)
		if !ok || targetScope(server.target) != pin.WorkloadIdentity {
			return nil, false
		}
		seen[key] = true
		servers[i] = server
	}
	return servers, true
}

func (p pendingSetup) panelAllowed(ctx context.Context, q db.Reader, actor *auth.User) (bool, error) {
	if actor == nil || actor.ID <= 0 || actor.ID == p.subject || actor.ID != p.issuer && !actor.IsPrimaryAdmin() ||
		!manualAccountDuties(actor, p.role, false) || p.email == "" && !panelCan(actor, "users:create", "users:manage") {
		return false, nil
	}
	exists, err := (db.Roles{Reader: q}).PanelRoleExists(ctx, p.role)
	if err != nil {
		return false, fmt.Errorf("verify invited panel role: %w", err)
	}
	if !exists {
		return false, nil
	}
	return panelRoleConveyable(ctx, q, p.role, actor)
}

// Validate every assignment under the same writer lock as activation. Count
// first, then verify every distinct pin so no later membership is exempted.
func (p pendingSetup) allowed(ctx context.Context, tx *sql.Tx, actorID int64, servers []access.Server) (bool, error) {
	permissions, err := auth.LoadPrimaryPerms(ctx, tx, actorID)
	if err != nil {
		return false, fmt.Errorf("read setup issuer permissions: %w", err)
	}
	actor := &auth.User{ID: actorID, Perms: permissions}
	if ok, err := p.panelAllowed(ctx, tx, actor); !ok || err != nil {
		return ok, err
	}
	var memberships int
	var workload bool
	err = tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?),
		EXISTS(SELECT 1 FROM user_role_bindings WHERE user_id=? AND binding_kind='workload')`, p.subject, p.subject).Scan(&memberships, &workload)
	if err != nil {
		return false, fmt.Errorf("read pending account assignments: %w", err)
	}
	if workload || memberships != len(servers) {
		return false, nil
	}
	if ok, err := accountWithoutOwnership(ctx, tx, p.subject); !ok || err != nil {
		return ok, err
	}
	issuerCtx := auth.WithUser(ctx, actor)
	for _, server := range servers {
		t := server.Target
		assignment, found, err := access.DirectMembership(ctx, tx, p.subject, t)
		if err != nil {
			return false, fmt.Errorf("read invited assignment: %w", err)
		}
		if !found || (len(assignment.Grants) == 0) == (len(assignment.RoleIDs) == 0) {
			return false, nil
		}
		snap, err := access.LoadIn(issuerCtx, tx, actorID, t)
		if err != nil {
			return false, fmt.Errorf("read invited server authority: %w", err)
		}
		invite := access.Request{Action: "members.invite", Operation: access.Projection("members.invite")}
		if snap.Decide(invite, memberGates(issuerCtx, server)).Status != access.Permitted {
			return false, nil
		}
		if !snap.PrimaryAdmin {
			count, err := pendingMemberReviews(ctx, tx, p.subject, t)
			if err != nil || count != 0 {
				return false, err
			}
		}
		rights, err := access.TransferSet(ctx, tx, t, assignment, assignment.RoleIDs)
		if errors.Is(err, db.ErrAccessChange) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("verify invited server rights: %w", err)
		}
		if !snap.CanTransfer(rights) {
			return false, nil
		}
	}
	return true, nil
}

// Recheck the exact invitation after hashing and remote lookups. Acceptance
// is authorized by the current link issuer. Renewal uses the signed-in actor.
func (p pendingSetup) confirm(w http.ResponseWriter, r *http.Request, tx *sql.Tx, store *db.Store, digest string, actorID int64, pins []memberTarget) bool {
	if !localEnrollmentEnabled(w, r, store, tx) {
		return false
	}
	current, err := readPendingSetup(r.Context(), tx, p.subject, digest)
	if errors.Is(err, sql.ErrNoRows) || err == nil && current != p {
		return accountDenied(w, r)
	}
	if err != nil {
		httperr.Write(w, r, err)
		return false
	}
	servers, valid := currentMemberTargets(r.Context(), store, tx, pins)
	if !valid {
		return accountDenied(w, r)
	}
	ok, err := p.allowed(r.Context(), tx, actorID, servers)
	if err != nil {
		httperr.Write(w, r, err)
		return false
	}
	return ok || accountDenied(w, r)
}

func (h *userHandler) renewAccountInvitation(w http.ResponseWriter, r *http.Request) {
	if refuseTokenCaller(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeAccessError(w, r, db.ErrAccessChange)
		return
	}
	ctx := r.Context()
	actor := auth.UserFromContext(ctx)
	cfg := memberEnrollmentConfig()
	if actor == nil || cfg.loginURL == "" || !manualAccountDuties(actor, assignedServersOnly, false) {
		accountDenied(w, r)
		return
	}
	p, err := readPendingSetup(ctx, h.db.DB, id, "")
	if errors.Is(err, sql.ErrNoRows) {
		accountDenied(w, r)
		return
	}
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	if !p.targets.Valid || actor.ID != p.issuer && !actor.IsPrimaryAdmin() {
		accountDenied(w, r)
		return
	}
	ctx = withOwnershipInventory(ctx)
	r = r.WithContext(ctx)
	servers, ok := p.resolve(ctx, access.RuntimeFrom(ctx))
	if !ok {
		accountDenied(w, r)
		return
	}
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if !p.confirm(w, r, tx, h.db, "", actor.ID, servers) {
		return
	}
	e, ok := (membershipHandler{h.db, h.auditor}).issueMemberSetup(w, r, tx, access.Target{}, p.subject, p.email, cfg)
	if !ok {
		return
	}
	if e.changed {
		details := map[string]any{"subjectId": p.subject, "primaryRole": p.role, "targets": json.RawMessage(p.targets.String)}
		if err := commitPolicyChange(r, tx, h.auditor, actor, strconv.FormatInt(id, 10), http.StatusOK, "account:renew-invitation", rand.Text(), details); err != nil {
			httperr.Write(w, r, err)
			return
		}
		e.deliver(ctx, h.db, cfg, p.username)
	}
	writeJSON(w, e)
}
