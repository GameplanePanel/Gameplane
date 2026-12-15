package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type invitationTarget struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
	access.DirectAssignment
}

type invitationRequest struct {
	Account  json.RawMessage    `json:"account,omitempty"`
	Username string             `json:"username,omitempty"`
	Targets  []invitationTarget `json:"targets"`
	Preview  string             `json:"preview,omitempty"`
}

type invitationImpact struct {
	UID       string          `json:"uid"`
	Decisions []access.Change `json:"decisions"`
}

type invitationResolver func(context.Context, string, string, string) (access.Server, error)

// encoding/json merges repeated fields, including different spellings of a
// struct field. A preview must describe one unambiguous recipient and grant.
func decodeInvitationRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
	var raw json.RawMessage
	if !decodeAccessRequest(w, r, &raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !uniqueInvitationFields(json.NewDecoder(bytes.NewReader(raw))) || dec.Decode(dst) != nil {
		writeAccessError(w, r, db.ErrAccessChange)
		return false
	}
	return true
}

func uniqueInvitationFields(dec *json.Decoder) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			name = strings.ToUpper(name)
			if err != nil || !ok || seen[name] || !uniqueInvitationFields(dec) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for dec.More() {
			if !uniqueInvitationFields(dec) {
				return false
			}
		}
	default:
		return true
	}
	_, err = dec.Token()
	return err == nil
}

func mountInvitations(r chi.Router, h membershipHandler) {
	resolve := func(ctx context.Context, cluster, ns, name string) (access.Server, error) {
		rt := access.RuntimeFrom(ctx)
		if rt == nil || rt.Registry == nil {
			return access.Server{}, db.ErrAccessChange
		}
		return rt.Resolve(ctx, cluster, ns, name)
	}
	r.Post("/users/invitations/preview", h.invitation(true, resolve))
	r.Post("/users/invitations", h.invitation(false, resolve))
}

// The same target and transfer checks serve single-member edits and combined
// invitations. A new account and every selected assignment commit together.
func (h membershipHandler) invitation(preview bool, resolve invitationResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		u := auth.UserFromContext(ctx)
		if u == nil {
			http.NotFound(w, r)
			return
		}
		if _, ok := auth.MCPTokenFromContext(ctx); ok {
			accountDenied(w, r)
			return
		}
		if _, ok := auth.SFTPCallerFromContext(ctx); ok {
			accountDenied(w, r)
			return
		}
		var body invitationRequest
		if !decodeInvitationRequest(w, r, &body) {
			return
		}
		create := len(body.Account) != 0
		if create == (body.Username != "") || len(body.Targets) == 0 || len(body.Targets) > 64 {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		var account createUserReq
		var cfg enrollmentConfig
		var hash string
		if create {
			if !decodeManualAccount(bytes.NewReader(body.Account), &account) {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			var ok bool
			hash, ok = validateManualAccount(w, r, account)
			if !ok {
				return
			}
			if hash == "" {
				cfg = memberEnrollmentConfig()
				if account.Email != "" && cfg.smtp == nil {
					accountDenied(w, r)
					return
				}
			}
		} else if !identifierRE.MatchString(body.Username) {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		servers := make([]access.Server, len(body.Targets))
		seen := map[[3]string]bool{}
		for i, selection := range body.Targets {
			if selection.Cluster == "" || !scope.Allowed(selection.Namespace) || selection.Name == "" || selection.UID == "" || (len(selection.RoleIDs) == 0) == (len(selection.Grants) == 0) {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			s, err := resolve(ctx, selection.Cluster, selection.Namespace, selection.Name)
			if err != nil || s.Target.UID != selection.UID {
				accountDenied(w, r)
				return
			}
			id := [3]string{s.Target.RegistrationUID, s.Target.NamespaceUID, s.Target.UID}
			if seen[id] {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			seen[id] = true
			servers[i] = s
		}
		tx, err := h.store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		actors := make([]access.Snapshot, len(servers))
		gates := make([]access.Gates, len(servers))
		for i, s := range servers {
			var ok bool
			actors[i], gates[i], ok = checkMemberOperation(w, r, tx, u.ID, s, "invite")
			if !ok {
				return
			}
		}
		var subject int64
		if create {
			if !authorizeManualAccount(w, r, tx, account) {
				return
			}
			if hash == "" && account.Email != "" && !localEnrollmentEnabled(w, r, h.store, tx) {
				return
			}
			var exists bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username=?)", account.Username).Scan(&exists); err != nil {
				writeAccessError(w, r, err)
				return
			}
			if exists {
				writeAccessError(w, r, db.ErrAccessConflict)
				return
			}
		} else {
			actor, ok := primaryActor(w, r, tx)
			if !ok {
				return
			}
			if !panelCan(actor, "users:lookup", "users:read") {
				accountDenied(w, r)
				return
			}
			if err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username=?", body.Username).Scan(&subject); err != nil {
				writeAccessError(w, r, err)
				return
			}
			if _, err := activeGrantRecipient(ctx, h.store, tx, subject); err != nil {
				writeAccessError(w, r, err)
				return
			}
		}
		var revision int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&revision); err != nil {
			writeAccessError(w, r, err)
			return
		}
		// Bind a new account by its reviewed identity and credential method.
		// An existing account additionally binds its immutable user ID.
		digest := []any{u.ID, subject, revision, account.Username, account.DisplayName, account.Email, account.Role, account.Password != "", body.Username, body.Targets}
		impacts := make([]invitationImpact, len(servers))
		events := make([]map[string]any, len(servers))
		for i, s := range servers {
			change := memberChange{Operation: "invite", DirectAssignment: body.Targets[i].DirectAssignment}
			var impact memberImpact
			var ok bool
			if create {
				change.Subject = account.Username
				impact, ok = checkNewMemberChange(w, r, tx, s.Target, actors[i], gates[i], change, account.Role)
			} else {
				impact, ok = checkMemberChange(w, r, tx, u.ID, subject, s.Target, actors[i], gates[i], change)
			}
			if !ok {
				return
			}
			// Status updates during provisioning do not change the reviewed grant.
			digest = append(digest, s.Target, s.Object.GetGeneration(), impact)
			events[i] = map[string]any{"scope": targetScope(s.Target), "serverUid": s.Target.UID,
				"before": impact.Before, "after": change.DirectAssignment, "decisions": impact.Changes}
			changes := impact.Changes
			if !actors[i].PrimaryAdmin {
				changes = access.DelegatePreview(actors[i], changes)
			}
			impacts[i] = invitationImpact{s.Target.UID, changes}
		}
		token, err := policyDigest(digest)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if preview {
			writeJSON(w, map[string]any{"preview": token, "targets": impacts})
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		var created userDTO
		if create {
			created, err = (&userHandler{db: h.store}).insertManualAccount(ctx, tx, account, hash)
			if err != nil {
				writeAccessError(w, r, err)
				return
			}
			subject = created.ID
		}
		for i, server := range servers {
			change := memberChange{Operation: "invite", DirectAssignment: body.Targets[i].DirectAssignment}
			if err := saveMember(ctx, tx, server.Target, subject, change); err != nil {
				writeAccessError(w, r, err)
				return
			}
		}
		// Install the new setup link only after all assignments are saved.
		// A later assignment change revokes any outstanding link.
		var enrollment *memberEnrollment
		if create && hash == "" {
			var ok bool
			enrollment, ok = h.startAccountSetup(w, r, tx, created, servers, cfg)
			if !ok {
				return
			}
		}
		if len(servers) == 1 {
			t := servers[0].Target
			audit.AttributeServer(ctx, targetScope(t), "members.invite", t.Name, t.UID)
		}
		details := map[string]any{"subjectId": subject, "targets": events, "createdAccount": create}
		if create {
			details["primaryRole"] = account.Role
			details["roleSource"] = "manual"
		}
		if err := commitPolicyChange(r, tx, h.auditor, u, strconv.FormatInt(subject, 10), http.StatusOK, "invite", token, details); err != nil {
			writeAccessError(w, r, err)
			return
		}
		out := map[string]any{"id": subject}
		if enrollment != nil {
			enrollment.deliver(ctx, h.store, cfg, created.Username)
			w.Header().Set("Cache-Control", "no-store")
			out["account"] = enrollment
		}
		writeJSON(w, out)
	}
}

func nameInvitedSource(d *access.Decision, username string) {
	for i := range d.Grants {
		if d.Grants[i].Kind == "direct-role" || d.Grants[i].Kind == "direct-grant" {
			d.Grants[i].ID = username
		}
	}
	for i := range d.Needed {
		nameInvitedSource(&d.Needed[i], username)
	}
}
