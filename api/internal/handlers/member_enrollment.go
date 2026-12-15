package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/go-chi/chi/v5"
)

type newMemberAccount struct {
	Role  string `json:"role"`
	Email string `json:"email,omitempty"`
}

type enrollmentConfig struct {
	loginURL string
	smtp     map[string][]byte
}

func memberEnrollmentConfig() enrollmentConfig {
	var c enrollmentConfig
	raw := os.Getenv("GAMEPLANE_INVITE_PUBLIC_URL")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.ContainsAny(raw, "?#%") ||
		strings.HasSuffix(u.Host, ":") || !inviteHost(u.Hostname()) || !invitePort(u.Port()) ||
		strings.HasPrefix(u.Host, "[") != strings.Contains(u.Hostname(), ":") || (u.Path != "" && u.Path != "/") {
		return c
	}
	u.Path = "/login"
	c.loginURL = u.String()
	config := make(map[string][]byte)
	for _, field := range []string{"host", "port", "from", "username", "password", "tls"} {
		config[field] = []byte(os.Getenv("GAMEPLANE_INVITE_SMTP_" + strings.ToUpper(field)))
	}
	// Never fall back to anonymous delivery on a partial credential rotation.
	if inviteHost(string(config["host"])) && invitePort(string(config["port"])) &&
		bareEmail(string(config["from"])) && (len(config["username"]) == 0) == (len(config["password"]) == 0) &&
		inviteSMTPUsesTLS(string(config["tls"])) {
		c.smtp = config
	}
	return c
}

func inviteHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	return validDNSHostName(host) && !strings.Contains(host, "_")
}

func invitePort(raw string) bool {
	if raw == "" {
		return true
	}
	port, err := strconv.ParseUint(raw, 10, 16)
	return err == nil && port != 0 && len(raw) <= 5
}

func inviteSMTPUsesTLS(mode string) bool {
	return mode == "" || mode == "starttls" || mode == "implicit"
}

// WarnInsecureMemberInvitations reports unsafe invitation transport at startup.
func WarnInsecureMemberInvitations() {
	cfg := memberEnrollmentConfig()
	if os.Getenv("GAMEPLANE_INVITE_PUBLIC_URL") != "" && cfg.loginURL == "" {
		slog.Warn("member setup links disabled: GAMEPLANE_INVITE_PUBLIC_URL requires an HTTPS dashboard origin")
	}
	if os.Getenv("GAMEPLANE_INVITE_SMTP_HOST") != "" && cfg.smtp == nil {
		slog.Warn("member invitation email disabled: verify the setup origin, SMTP host, port, sender, both credentials and starttls or implicit TLS")
	}
}

func bareEmail(value string) bool {
	addr, err := mail.ParseAddress(value)
	return err == nil && addr.Address == value && !strings.ContainsAny(value, ",\r\n")
}

func inviteDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type memberEnrollment struct {
	UserID   int64  `json:"userId,omitempty"`
	Status   string `json:"status"`
	SetupURL string `json:"setupUrl,omitempty"`
	changed  bool
	email    string
	token    string
}

// A setup link belongs only to the unclaimed account and exact primary
// assignment created with it. An existing, unrelated pending account cannot
// qualify through a matching name or email. Only deletion sets issuer_id
// to NULL. The caller must then require a current primary admin for renewal,
// and acceptance independently rechecks the actor that issued the new link.
const pendingAccountSQL = `u.email=i.email AND u.session_epoch=i.session_epoch
	AND u.role=i.primary_role AND u.role_source='manual' AND u.suspended=0 AND COALESCE(u.pw_hash,'')=''
	AND EXISTS(SELECT 1 FROM user_role_bindings b WHERE b.user_id=u.id AND b.role_name=u.role
		AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*')
	AND NOT EXISTS(SELECT 1 FROM oidc_links l WHERE l.user_id=u.id)
	AND (i.issuer_id IS NULL OR EXISTS(SELECT 1 FROM users issuer WHERE issuer.id=i.issuer_id AND issuer.suspended=0
		AND NOT EXISTS(SELECT 1 FROM member_account_invitations pending WHERE pending.user_id=issuer.id)))`

const pendingMemberSQL = pendingAccountSQL + ` AND i.targets IS NULL AND u.role=?`

// The provider can be disabled between the initial check and taking the
// user-management lock. Issue and redeem only under the committed policy.
func localEnrollmentEnabled(w http.ResponseWriter, r *http.Request, store *db.Store, tx *sql.Tx) bool {
	enabled, _, err := store.EnabledSignIns(r.Context(), tx)
	if err != nil {
		httperr.Write(w, r, err)
		return false
	}
	return enabled || accountDenied(w, r)
}

func (h membershipHandler) resolveMemberSubject(w http.ResponseWriter, r *http.Request, tx *sql.Tx, t access.Target, body memberChange, cfg enrollmentConfig) (memberEnrollment, bool) {
	ctx := r.Context()
	var e memberEnrollment
	if body.Operation == "invite" {
		actor, ok := primaryActor(w, r, tx)
		if !ok {
			return e, false
		}
		if !panelCan(actor, "users:lookup", "users:read") {
			return e, accountDenied(w, r)
		}
		if body.NewAccount != nil {
			email := body.NewAccount.Email
			if body.NewAccount.Role != assignedServersOnly || !identifierRE.MatchString(body.Subject) || email != "" && !bareEmail(email) {
				writeAccessError(w, r, db.ErrAccessChange)
				return e, false
			}
			if !authorizeManualAccount(w, r, tx, createUserReq{Username: body.Subject, Email: email, Role: body.NewAccount.Role}) {
				return e, false
			}
			if email != "" && cfg.smtp == nil {
				return e, accountDenied(w, r)
			}
		}
	}
	var err error
	switch {
	case body.UserID > 0 && body.Subject == "" && body.NewAccount == nil:
		e.UserID = body.UserID
	case body.UserID == 0 && body.Subject != "" && body.Operation != "invite":
		err = tx.QueryRowContext(ctx, `SELECT m.user_id FROM server_access_memberships m JOIN users u ON u.id=m.user_id
			WHERE u.username=? AND m.registration_uid=? AND m.namespace_uid=? AND m.server_uid=?`, body.Subject, t.RegistrationUID, t.NamespaceUID, t.UID).Scan(&e.UserID)
	case body.UserID == 0 && body.Subject != "":
		err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username=?", body.Subject).Scan(&e.UserID)
	default:
		err = db.ErrAccessChange
	}
	if body.NewAccount != nil && errors.Is(err, sql.ErrNoRows) {
		e.Status = "new"
		return e, true
	}
	if err != nil {
		writeAccessError(w, r, err)
		return e, false
	}
	if body.NewAccount != nil {
		// A name claimed after preview must not redirect an invitation.
		writeAccessError(w, r, db.ErrAccessConflict)
		return e, false
	}
	if body.Operation == "invite" {
		if _, err := activeGrantRecipient(ctx, h.store, tx, e.UserID); err != nil {
			writeAccessError(w, r, err)
			return e, false
		}
	}
	return e, true
}

func (h membershipHandler) createMemberAccount(w http.ResponseWriter, r *http.Request, tx *sql.Tx, actorID int64, t access.Target, body memberChange, cfg enrollmentConfig) (memberEnrollment, bool) {
	ctx := r.Context()
	email := body.NewAccount.Email
	created, err := (&userHandler{db: h.store}).insertManualAccount(ctx, tx, createUserReq{Username: body.Subject, Email: email, Role: body.NewAccount.Role}, "")
	if err != nil {
		writeAccessError(w, r, err)
		return memberEnrollment{}, false
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch)
		SELECT id,?,?,?,?,?,session_epoch FROM users WHERE id=?`, actorID, t.RegistrationUID, t.NamespaceUID, t.UID, email, created.ID); err != nil {
		writeAccessError(w, r, fmt.Errorf("record server invitation: %w", err))
		return memberEnrollment{}, false
	}
	return h.issueMemberSetup(w, r, tx, t, created.ID, email, cfg)
}

func (h membershipHandler) issueMemberSetup(w http.ResponseWriter, r *http.Request, tx *sql.Tx, t access.Target, subject int64, email string, cfg enrollmentConfig) (memberEnrollment, bool) {
	ctx := r.Context()
	e := memberEnrollment{UserID: subject}
	actor, ok := primaryActor(w, r, tx)
	if !ok {
		return e, false
	}
	// Creation can reserve a manual account before local setup is available.
	// Email delivery and renewal always require a usable setup link.
	available := cfg.loginURL != ""
	if available {
		enabled, _, err := h.store.EnabledSignIns(ctx, tx)
		if err != nil {
			httperr.Write(w, r, fmt.Errorf("check account setup availability: %w", err))
			return e, false
		}
		available = enabled
	}
	canSetPassword := panelCan(actor, "users:create", "users:manage") && available
	if email != "" && (cfg.smtp == nil || !available) {
		accountDenied(w, r)
		return e, false
	}
	var attemptedAt, expiresAt int64
	var delivered int
	err := tx.QueryRowContext(ctx, `SELECT i.attempted_at,i.expires_at,i.delivered FROM member_account_invitations i JOIN users u ON u.id=i.user_id
		WHERE i.user_id=? AND (i.issuer_id=? OR ?) AND i.registration_uid=? AND i.namespace_uid=? AND i.server_uid=? AND i.email=? AND
		((i.targets IS NULL AND i.primary_role=? AND i.server_uid<>'') OR (i.targets IS NOT NULL AND i.server_uid='')) AND `+pendingAccountSQL,
		subject, actor.ID, actor.IsPrimaryAdmin(), t.RegistrationUID, t.NamespaceUID, t.UID, email, assignedServersOnly).Scan(&attemptedAt, &expiresAt, &delivered)
	if errors.Is(err, sql.ErrNoRows) {
		return e, accountDenied(w, r)
	}
	if err != nil {
		writeAccessError(w, r, fmt.Errorf("read invitation delivery state: %w", err))
		return e, false
	}
	e.Status = "pending"
	if email == "" && !canSetPassword {
		return e, true
	}
	now := time.Now()
	if email != "" && expiresAt > now.Unix() {
		if delivered != 0 {
			e.Status = "emailed"
			return e, true
		}
		if attemptedAt+60 > now.Unix() {
			e.Status = "sending"
			return e, true
		}
	}
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		httperr.Write(w, r, err)
		return e, false
	}
	e.token = base64.RawURLEncoding.EncodeToString(secret[:])
	_, err = tx.ExecContext(ctx, "UPDATE member_account_invitations SET token_hash=?,expires_at=?,attempted_at=?,delivered=0,token_issuer_id=? WHERE user_id=?",
		inviteDigest(e.token), now.Add(time.Hour).Unix(), now.Unix(), actor.ID, e.UserID)
	if err != nil {
		writeAccessError(w, r, fmt.Errorf("save account invitation digest: %w", err))
		return e, false
	}
	e.changed = true
	e.email = email
	if email == "" {
		e.Status, e.SetupURL = "manual", cfg.loginURL+"#invite="+e.token
	}
	return e, true
}

// Finish delivery after both validation of the proposed assignment and commit
// of the account and digest. SMTP never holds the user-management writer lock.
func (e *memberEnrollment) deliver(ctx context.Context, store *db.Store, cfg enrollmentConfig, username string) {
	if e.email == "" || e.token == "" {
		return
	}
	cfg.smtp["to"] = []byte(e.email)
	body := "You have been invited to Gameplane as " + username + ". Set your password using this link within one hour:\r\n\r\n" + cfg.loginURL + "#invite=" + e.token
	err := notify.SendEmail(ctx, cfg.smtp, "Set up your Gameplane account", body)
	e.Status = "emailFailed"
	delivered := 0
	if err == nil {
		e.Status, delivered = "emailed", 1
	}
	// A server crash or DB outage leaves a short lease. The same authorized
	// issuer can retry account setup and replace the old token after it expires.
	_, _ = store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET delivered=?,attempted_at=0 WHERE user_id=? AND token_hash=?", delivered, e.UserID, inviteDigest(e.token))
}

// Reissue to the original recipient after confirmation, including when the
// first link expired. The caller cannot supply a new email, username or grant.
func (h membershipHandler) renewInvitation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.UserFromContext(ctx)
	b, ok := access.ServerFrom(ctx)
	if !ok || u == nil || r.Header.Get("X-Gameplane-Server-UID") != b.Server.Target.UID {
		writeAccessError(w, r, db.ErrAccessConflict)
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "user"), 10, 64)
	if err != nil || id <= 0 {
		writeAccessError(w, r, db.ErrAccessChange)
		return
	}
	cfg := memberEnrollmentConfig()
	if cfg.loginURL == "" || !auth.NewRegistry(h.store, nil, nil, "", nil).LocalEnabled(ctx) {
		accountDenied(w, r)
		return
	}
	ctx = withOwnershipInventory(ctx)
	r = r.WithContext(ctx)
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
	actor, _, ok := checkMemberOperation(w, r, tx, u.ID, server, "invite")
	if !ok {
		return
	}
	if !actor.PrimaryAdmin {
		pending, err := pendingMemberReviews(ctx, tx, id, t)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if id == u.ID || pending != 0 {
			accountDenied(w, r)
			return
		}
	}
	a, found, err := access.DirectMembership(ctx, tx, id, t)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if (len(a.Grants) == 0) == (len(a.RoleIDs) == 0) {
		accountDenied(w, r)
		return
	}
	rights, err := access.TransferSet(ctx, tx, t, a, a.RoleIDs)
	if err != nil {
		writeAccessError(w, r, err)
		return
	}
	if !actor.CanTransfer(rights) {
		accountDenied(w, r)
		return
	}
	var username, email string
	err = tx.QueryRowContext(ctx, `SELECT u.username,i.email FROM member_account_invitations i JOIN users u ON u.id=i.user_id
		WHERE i.user_id=? AND i.registration_uid=? AND i.namespace_uid=? AND i.server_uid=?
		AND (i.issuer_id=? OR ?)`, id, t.RegistrationUID, t.NamespaceUID, t.UID, u.ID, actor.PrimaryAdmin).Scan(&username, &email)
	if err != nil {
		writeAccessError(w, r, err)
		return
	}
	if !authorizeManualAccount(w, r, tx, createUserReq{Username: username, Email: email, Role: assignedServersOnly}) {
		return
	}
	if !invitationScopeAllowed(w, r, tx, id, t) {
		return
	}
	e, ok := h.issueMemberSetup(w, r, tx, t, id, email, cfg)
	if !ok {
		return
	}
	if e.Status == "pending" && !e.changed {
		accountDenied(w, r)
		return
	}
	if e.changed {
		if err := commitPolicyChange(r, tx, h.auditor, u, strconv.FormatInt(id, 10), http.StatusOK, "member:renew-invitation", rand.Text(), map[string]any{"subjectId": id, "scope": targetScope(t), "serverUid": t.UID}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		e.deliver(ctx, h.store, cfg, username)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, e)
}

// Only the membership tied to the invitation may be activated by its token.
// The issuer can control the recipient address as well as a manual link.
func invitationScopeAllowed(w http.ResponseWriter, r *http.Request, tx *sql.Tx, id int64, t access.Target) bool {
	allowed, err := accountWithoutWorkloadAccess(r.Context(), tx, id, t)
	if err != nil {
		httperr.Write(w, r, err)
		return false
	}
	return allowed || accountDenied(w, r)
}

// AcceptMemberInvitation initializes a credential only for the pending account
// tied to the submitted token. It neither grants membership nor signs anyone in.
func AcceptMemberInvitation(rt *access.Runtime, registry *auth.Registry) http.HandlerFunc {
	store := rt.Store
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		w.Header().Set("Cache-Control", "no-store")
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if !registry.LocalEnabled(ctx) || err != nil || media != "application/json" {
			accountDenied(w, r)
			return
		}
		var body struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		if len(body.Password) < auth.MinPasswordLen {
			httperr.WriteMessage(w, r, messages.New("server.users.password_too_short", nil))
			return
		}
		if len(body.Password) > 1024 {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		if len(body.Token) != 43 {
			accountDenied(w, r)
			return
		}
		digest := inviteDigest(body.Token)
		pending, err := readPendingSetup(ctx, store.DB, 0, digest)
		if errors.Is(err, sql.ErrNoRows) {
			accountDenied(w, r)
			return
		}
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		hash, err := auth.HashPassword(ctx, body.Password)
		if err != nil {
			if !auth.WriteIfPasswordBusy(w, r, err) {
				httperr.Write(w, r, err)
			}
			return
		}
		// Check the secret before inventorying clusters. Hold the SQL writer
		// lock only for the final token, ownership revision and grant checks.
		ctx = withOwnershipInventory(access.WithRuntime(ctx, rt))
		r = r.WithContext(ctx)
		servers, ok := pending.resolve(ctx, rt)
		if !ok {
			accountDenied(w, r)
			return
		}
		tx, err := store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		if !pending.confirm(w, r, tx, store, digest, pending.tokenIssuer, servers) {
			return
		}
		if _, err = tx.ExecContext(ctx, "UPDATE users SET pw_hash=?,session_epoch=session_epoch+1,updated_at=? WHERE id=?", hash, db.NowTimestamp(), pending.subject); err != nil {
			httperr.Write(w, r, fmt.Errorf("initialize invited account: %w", err))
			return
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM member_account_invitations WHERE user_id=?", pending.subject); err != nil {
			httperr.Write(w, r, fmt.Errorf("consume account invitation: %w", err))
			return
		}
		if err = tx.Commit(); err != nil {
			httperr.Write(w, r, fmt.Errorf("complete account setup: %w", err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
