package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

const assignedServersOnly = "@assigned-servers-only"

// An existing invitee or ownership recipient needs a usable sign-in method.
// Recheck in the management transaction and hide ineligible accounts just
// like unknown ones. A new, pending account has a separate enrollment path.
func activeGrantRecipient(ctx context.Context, store *db.Store, q db.Reader, id int64) (string, error) {
	if id <= 0 {
		return "", sql.ErrNoRows
	}
	recipients, err := eligibleRecipients(ctx, store, q, recipientFilter{id: id})
	if err != nil {
		return "", err
	}
	if len(recipients) != 1 {
		return "", sql.ErrNoRows
	}
	return recipients[0].Username, nil
}

type recipientFilter struct {
	id, exclude int64
	username    string
}

// Use one eligibility check for exact mutations and the owner-only picker.
// Multiple working sign-in methods still identify just one account.
func eligibleRecipients(ctx context.Context, store *db.Store, q db.Reader, filter recipientFilter) ([]directoryEntry, error) {
	local, issuers, err := store.EnabledSignIns(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read sign-in methods for grant: %w", err)
	}
	stmt := `SELECT u.id, u.username, COALESCE(u.pw_hash,'')<>'', COALESCE(l.issuer,'')
		FROM users u LEFT JOIN oidc_links l ON l.user_id=u.id AND l.subject<>''
		WHERE u.suspended=0 AND u.id<>?
			AND NOT EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)`
	args := []any{filter.exclude}
	if filter.id != 0 {
		stmt += " AND u.id=?"
		args = append(args, filter.id)
	}
	if filter.username != "" {
		stmt += " AND u.username=?"
		args = append(args, filter.username)
	}
	rows, err := q.QueryContext(ctx, stmt+" ORDER BY u.id", args...)
	if err != nil {
		return nil, fmt.Errorf("load grant recipients: %w", err)
	}
	defer func() { _ = rows.Close() }()
	recipients := []directoryEntry{}
	for rows.Next() {
		var entry directoryEntry
		var credential bool
		var issuer string
		if err := rows.Scan(&entry.ID, &entry.Username, &credential, &issuer); err != nil {
			return nil, fmt.Errorf("read grant recipient: %w", err)
		}
		eligible := local && credential || issuer != "" && issuers[issuer]
		if !eligible || len(recipients) > 0 && recipients[len(recipients)-1].ID == entry.ID {
			continue
		}
		recipients = append(recipients, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate grant recipients: %w", err)
	}
	return recipients, nil
}

func panelCan(actor *auth.User, keys ...string) bool {
	for _, key := range keys {
		if actor.Can(key, false, "", "") {
			return true
		}
	}
	return false
}

func accountDenied(w http.ResponseWriter, req *http.Request) bool {
	httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
	return false
}

// Panel reads can be available to read-only tokens. They must not advertise
// browser-only controls even if the account holds the matching permissions.
func isPanelSession(ctx context.Context) bool {
	_, token := auth.MCPTokenFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	return auth.UserFromContext(ctx) != nil && !token && !sftp
}

// panelBrowser checks the initiating browser credential in the same snapshot
// as the policy decision. A live account and unchanged role do not suffice if
// the requester logged out or reset the password while a request was in flight.
func panelBrowser(w http.ResponseWriter, req *http.Request, q db.Reader) bool {
	if refuseTokenCaller(w, req) {
		return false
	}
	_, err := auth.WorkloadCredentialRole(req.Context(), q)
	if errors.Is(err, auth.ErrCredentialSessionChanged) {
		return accountDenied(w, req)
	}
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("verify panel session: %w", err))
		return false
	}
	return true
}

// Reload privileges before disclosing credential metadata or changing access.
// Writers pass their locked transaction so reassignment racing an invitation
// cannot lend a stale grant.
func primaryActor(w http.ResponseWriter, req *http.Request, q db.Reader) (*auth.User, bool) {
	user := auth.UserFromContext(req.Context())
	if user == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return nil, false
	}
	if !panelBrowser(w, req, q) {
		return nil, false
	}
	perms, err := auth.LoadPrimaryPerms(req.Context(), q, user.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	actor := *user
	actor.Perms = perms
	return &actor, true
}

func panelRoleWithinCeiling(w http.ResponseWriter, req *http.Request, q db.Reader, role string, actor *auth.User) bool {
	allowed, err := panelRoleConveyable(req.Context(), q, role, actor)
	if err != nil {
		httperr.Write(w, req, err)
		return false
	}
	if !allowed {
		return accountDenied(w, req)
	}
	return true
}

func panelRoleConveyable(ctx context.Context, q db.Reader, role string, actor *auth.User) (bool, error) {
	if actor.IsPrimaryAdmin() {
		return true, nil
	}
	grants, err := roleColumn(ctx, q, "SELECT permission FROM role_permissions WHERE role_name=? ORDER BY permission", role)
	if err != nil {
		return false, fmt.Errorf("read permissions for account ceiling: %w", err)
	}
	choices, err := readTargetSelections(ctx, q, role)
	if err != nil {
		return false, fmt.Errorf("read target selections for account ceiling: %w", err)
	}
	return canConveyPanelGrants(ctx, q, actor, grants, choices)
}

// canConveyPanelGrants also drives the dashboard role picker. Writes recheck it under their policy lock.
func canConveyPanelGrants(ctx context.Context, q db.Reader, actor *auth.User, grants []string, choices panelChoiceSet) (bool, error) {
	if actor.IsPrimaryAdmin() {
		return true, nil
	}
	for _, grant := range grants {
		if !panelKeyGrantable(actor, grant) {
			return false, nil
		}
		if panelWorkloadChoice(grant) || registrationSelectionKey(grant) || grant == "cluster:register" {
			values := choices[grant]
			if grant == "servers:security" && len(values) == 0 {
				def, _ := rbac.LookupFleetPermission(grant)
				values = def.Selection.Fields
			}
			ok, err := panelChoiceCeiling(ctx, q, actor, grant, values)
			if err != nil {
				return false, fmt.Errorf("check account role selection: %w", err)
			}
			if !ok {
				return false, nil
			}
		}
	}
	return true, nil
}

// Accept exactly one explicit primary choice. JSON decoders normally collapse
// repeated object keys to their last value, which can hide conflicting choices.
func decodeManualAccount(body io.Reader, account *createUserReq) bool {
	dec := json.NewDecoder(body)
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	fields := map[string]*string{
		"username": &account.Username, "displayName": &account.DisplayName,
		"email": &account.Email, "password": &account.Password, "role": &account.Role,
	}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		dst := fields[name]
		value, readErr := dec.Token()
		field, isString := value.(string)
		if err != nil || !ok || dst == nil || readErr != nil || !isString {
			return false
		}
		*dst = field
		delete(fields, name)
	}
	end, err := dec.Token()
	return err == nil && end == json.Delim('}') && dec.Decode(new(any)) == io.EOF && account.Role != ""
}

func (h *userHandler) exactAccount(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !panelCan(auth.UserFromContext(req.Context()), "users:lookup", "users:read") {
		accountDenied(w, req)
		return
	}
	names := req.URL.Query()["username"]
	if len(names) != 1 || !identifierRE.MatchString(names[0]) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_username", nil))
		return
	}
	rows, err := eligibleRecipients(req.Context(), h.db, h.db.DB, recipientFilter{username: names[0]})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if len(rows) != 1 {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	writeJSON(w, rows[0])
}
