package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/mail"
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
	Email string `json:"email,omitempty"`
}

type enrollmentConfig struct {
	loginURL string
	smtp     map[string][]byte
}

func memberEnrollmentConfig() enrollmentConfig {
	var c enrollmentConfig
	u, err := url.Parse(os.Getenv("GAMEPLANE_INVITE_PUBLIC_URL"))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return c
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return c
	}
	u.Path = "/login"
	c.loginURL = u.String()
	config := make(map[string][]byte)
	for _, field := range []string{"host", "port", "from", "username", "password", "tls"} {
		config[field] = []byte(os.Getenv("GAMEPLANE_INVITE_SMTP_" + strings.ToUpper(field)))
	}
	mode := string(config["tls"])
	if len(config["host"]) > 0 && bareEmail(string(config["from"])) &&
		(mode == "" || mode == "starttls" || mode == "implicit" || mode == "none" && loopback && len(config["username"]) == 0 && len(config["password"]) == 0) {
		c.smtp = config
	}
	return c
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
	UserID   int64  `json:"userId"`
	Status   string `json:"status"`
	SetupURL string `json:"setupUrl,omitempty"`
	changed  bool
	email    string
	token    string
}

func (h membershipHandler) inviteSubject(w http.ResponseWriter, r *http.Request, tx *sql.Tx, actorID int64, t access.Target, body memberChange, cfg enrollmentConfig) (memberEnrollment, bool) {
	ctx := r.Context()
	var e memberEnrollment
	var err error
	switch {
	case body.UserID > 0 && body.Subject == "" && body.NewAccount == nil:
		err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id=?", body.UserID).Scan(&e.UserID)
	case body.UserID == 0 && body.Subject != "":
		err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE username=?", body.Subject).Scan(&e.UserID)
	default:
		err = db.ErrAccessChange
	}
	if body.NewAccount == nil || err != nil && !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			writeAccessError(w, r, err)
		}
		return e, err == nil
	}
	newAccount := errors.Is(err, sql.ErrNoRows)
	email := body.NewAccount.Email
	account := createUserReq{Username: body.Subject, Email: email, Role: assignedServersOnly}
	if !identifierRE.MatchString(account.Username) || email != "" && !bareEmail(email) {
		writeAccessError(w, r, db.ErrAccessChange)
		return e, false
	}
	// The account-create permission and exact lookup are separate from an
	// invitation on this server. Recheck primary permissions under the write lock.
	if !authorizeManualAccount(w, r, tx, account) {
		return e, false
	}
	actor, ok := primaryActor(w, r, tx)
	if !ok {
		return e, false
	}
	canSetPassword := panelCan(actor, "users:create", "users:manage") && cfg.loginURL != ""
	if email != "" && cfg.smtp == nil {
		accountDenied(w, r)
		return e, false
	}
	if newAccount {
		created, err := (&userHandler{db: h.store}).insertManualAccount(ctx, tx, account, "")
		if err != nil {
			writeAccessError(w, r, err)
			return e, false
		}
		e.UserID, e.changed = created.ID, true
		_, err = tx.ExecContext(ctx, `INSERT INTO member_account_invitations(user_id, issuer_id, registration_uid, namespace_uid, server_uid, email, session_epoch)
			SELECT id,?,?,?,?,?,session_epoch FROM users WHERE id=?`, actorID, t.RegistrationUID, t.NamespaceUID, t.UID, email, e.UserID)
		if err != nil {
			writeAccessError(w, r, err)
			return e, false
		}
	}
	var attemptedAt, expiresAt int64
	var delivered int
	err = tx.QueryRowContext(ctx, `SELECT i.attempted_at,i.expires_at,i.delivered FROM member_account_invitations i JOIN users u ON u.id=i.user_id
		WHERE i.user_id=? AND (i.issuer_id=? OR ?) AND i.registration_uid=? AND i.namespace_uid=? AND i.server_uid=? AND i.email=? AND u.email=i.email
		AND u.session_epoch=i.session_epoch AND u.role=? AND u.role_source='manual' AND u.suspended=0 AND (u.pw_hash IS NULL OR u.pw_hash='')
		AND NOT EXISTS(SELECT 1 FROM oidc_links l WHERE l.user_id=u.id)`, e.UserID, actorID, actor.IsPrimaryAdmin(), t.RegistrationUID, t.NamespaceUID, t.UID, email, assignedServersOnly).Scan(&attemptedAt, &expiresAt, &delivered)
	if errors.Is(err, sql.ErrNoRows) {
		// Never send a setup link or change an existing account's contact address.
		if email != "" {
			writeAccessError(w, r, db.ErrAccessConflict)
			return e, false
		}
		e.Status = "existing"
		return e, true
	}
	if err != nil {
		writeAccessError(w, r, err)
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
	_, err = tx.ExecContext(ctx, "UPDATE member_account_invitations SET token_hash=?,expires_at=?,attempted_at=?,delivered=0 WHERE user_id=?",
		inviteDigest(e.token), now.Add(time.Hour).Unix(), now.Unix(), e.UserID)
	if err != nil {
		writeAccessError(w, r, err)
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
	// issuer can retry the preview and replace the old token after it expires.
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
	tx, err := h.store.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	t := b.Server.Target
	actor, _, ok := checkMemberOperation(w, r, tx, u.ID, b.Server, "invite")
	if !ok {
		return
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
	e, ok := h.inviteSubject(w, r, tx, u.ID, t, memberChange{Subject: username, NewAccount: &newMemberAccount{Email: email}}, cfg)
	if !ok {
		return
	}
	if e.Status == "existing" || e.Status == "pending" && !e.changed {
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

// AcceptMemberInvitation initializes a credential only for the pending account
// tied to the submitted token. It neither grants membership nor signs anyone in.
func AcceptMemberInvitation(store *db.Store, registry *auth.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		w.Header().Set("Cache-Control", "no-store")
		if !registry.LocalEnabled(ctx) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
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
		const valid = `SELECT u.id FROM member_account_invitations i JOIN users u ON u.id=i.user_id
			JOIN users issuer ON issuer.id=i.issuer_id WHERE i.token_hash=? AND i.expires_at>?
			AND u.email=i.email AND u.session_epoch=i.session_epoch AND u.role=? AND u.role_source='manual' AND u.suspended=0 AND (u.pw_hash IS NULL OR u.pw_hash='')
			AND NOT EXISTS(SELECT 1 FROM oidc_links l WHERE l.user_id=u.id)`
		var id int64
		if err := store.DB.QueryRowContext(ctx, valid, digest, time.Now().Unix(), assignedServersOnly).Scan(&id); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				httperr.Write(w, r, err)
			} else {
				accountDenied(w, r)
			}
			return
		}
		hash, err := auth.HashPassword(ctx, body.Password)
		if err != nil {
			if !auth.WriteIfPasswordBusy(w, r, err) {
				httperr.Write(w, r, err)
			}
			return
		}
		tx, err := store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		if err = tx.QueryRowContext(ctx, valid, digest, time.Now().Unix(), assignedServersOnly).Scan(&id); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				httperr.Write(w, r, err)
			} else {
				accountDenied(w, r)
			}
			return
		}
		if _, err = tx.ExecContext(ctx, "UPDATE users SET pw_hash=?,session_epoch=session_epoch+1,updated_at=? WHERE id=?", hash, db.NowTimestamp(), id); err == nil {
			_, err = tx.ExecContext(ctx, "DELETE FROM member_account_invitations WHERE user_id=?", id)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
