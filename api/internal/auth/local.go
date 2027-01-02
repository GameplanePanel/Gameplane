package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// Local handles local (username/password) authentication.
type Local struct {
	db *db.Store
}

// NewLocal returns a new Local auth handler.
func NewLocal(store *db.Store) *Local { return &Local{db: store} }

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// userJSON is the wire shape of an authenticated user. It matches the
// dashboard's User type and the /users/me response exactly, so the
// frontend can seed its cached identity straight from the login reply.
type userJSON struct {
	ID                   int64                          `json:"id"`
	Username             string                         `json:"username"`
	DisplayName          string                         `json:"displayName"`
	Email                string                         `json:"email"`
	Role                 string                         `json:"role"`
	Provider             string                         `json:"provider"`
	CreatedAt            string                         `json:"createdAt"`
	Permissions          map[string][]string            `json:"permissions,omitempty"`
	PermissionsByCluster map[string]map[string][]string `json:"permissionsByCluster,omitempty"`
	AccessResetNotice    bool                           `json:"accessResetNotice,omitempty"`
	// Preferences mirrors the "preferences" field GET /users/me embeds
	// (api/internal/handlers/users_list.go userDTO.Preferences), so the login
	// response seeds the dashboard's theme without a second round-trip
	// (D3, 2026-09-23; handlers can't be imported here — auth already sits
	// below handlers in the import graph — so this DTO is a deliberate
	// duplicate of handlers.userPreferencesDTO; keep both in sync).
	Preferences *userPreferencesJSON `json:"preferences,omitempty"`
}

// customColorsJSON mirrors handlers.customColorsDTO.
type customColorsJSON struct {
	Accent  string `json:"accent"`
	Surface string `json:"surface"`
}

// userPreferencesJSON mirrors handlers.userPreferencesDTO
// (api/internal/handlers/users.go) field-for-field and tag-for-tag.
type userPreferencesJSON struct {
	ThemeType        string            `json:"themeType"`
	PresetID         string            `json:"presetId"`
	AppearanceMode   string            `json:"appearanceMode"`
	CustomColors     *customColorsJSON `json:"customColors"`
	CustomCSSEnabled bool              `json:"customCssEnabled"`
	CustomCSS        *string           `json:"customCss"`
	UpdatedAt        string            `json:"updatedAt"`
}

// newUserPreferencesJSON mirrors handlers.preferencesDTO.
func newUserPreferencesJSON(p db.UserPreferences) *userPreferencesJSON {
	out := &userPreferencesJSON{
		ThemeType:        p.ThemeType,
		PresetID:         p.PresetID,
		AppearanceMode:   p.AppearanceMode,
		CustomCSSEnabled: p.CustomCSSEnabled,
		CustomCSS:        p.CustomCSS,
		UpdatedAt:        p.UpdatedAt,
	}
	if p.CustomAccent != nil || p.CustomSurface != nil {
		out.CustomColors = &customColorsJSON{}
		if p.CustomAccent != nil {
			out.CustomColors.Accent = *p.CustomAccent
		}
		if p.CustomSurface != nil {
			out.CustomColors.Surface = *p.CustomSurface
		}
	}
	return out
}

func newUserJSON(u *User, prefs db.UserPreferences) userJSON {
	return userJSON{
		ID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
		Email: u.Email, Role: u.Role, Permissions: PermsToJSON(u.Perms),
		PermissionsByCluster: PermsByClusterToJSON(u.Perms),
		Preferences:          newUserPreferencesJSON(prefs),
	}
}

// AccessResetNotice reports only whether the account was affected by the
// reset. Resolution does not erase that fact. Inventory and review details
// remain available only through the protected administrator routes.
func AccessResetNotice(ctx context.Context, q db.Reader, userID int64) (bool, error) {
	var affected bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM access_reset_review
		WHERE subject_id=? AND source IN ('collaborator','supplemental'))`, userID).Scan(&affected)
	if err != nil {
		return false, fmt.Errorf("check personal access reset notice: %w", err)
	}
	return affected, nil
}

type loginResp struct {
	User userJSON `json:"user"`
	CSRF string   `json:"csrf"`
}

func loginJSONContentType(h http.Header) bool {
	values := h.Values("Content-Type")
	if len(values) != 1 {
		return false
	}
	mediaType, params, err := mime.ParseMediaType(values[0])
	if err != nil || mediaType != "application/json" {
		return false
	}
	charset, present := params["charset"]
	return !present || strings.EqualFold(charset, "utf-8") || strings.EqualFold(charset, "utf8")
}

// HandleLogin serves POST /auth/login. reg gates the whole method: when
// the admin has disabled the local provider, every request gets the same
// neutral 403 before any credential is read — the branch is
// provider-level, not per-user, so it can't become an enumeration oracle.
func (l *Local) HandleLogin(sessions *SessionStore, reg *Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if reg != nil {
			enabled, err := reg.localEnabled(req.Context())
			if err != nil {
				httperr.WriteCode(w, req, http.StatusServiceUnavailable, err)
				return
			}
			if !enabled {
				httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login method disabled"))
				return
			}
		}
		// Enforce JSON content-type — a cross-site form POST can carry
		// Cookie but not application/json (without CORS preflight), so
		// rejecting non-JSON here is cheap defense-in-depth on top of
		// the CSRF token check on the mutation path.
		if !loginJSONContentType(req.Header) {
			httperr.WriteCode(w, req, http.StatusUnsupportedMediaType, errors.New("expected application/json"))
			return
		}
		var body loginReq
		if !strictjson.DecodeNonNullBody(w, req, &body, 1<<20) {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("bad request"))
			return
		}
		// Per-username throttle layered on top of the per-IP LoginLimiter:
		// a distributed attacker with a botnet still burns through
		// usernames at full speed when limiting is IP-only. Checked for
		// every submitted username (valid or not) so the decision doesn't
		// leak existence.
		// A browser that already signed in to this account carries the
		// login-device cookie and skips the per-username bucket (the per-IP
		// LoginLimiter still applies), so failed logins from elsewhere can't
		// lock the account's owner out.
		if body.Username != "" && !knownLoginDevice(req, body.Username) && !LoginUserLimiter.requestBudget(w, req, body.Username) {
			return
		}
		// Every branch below that returns 401 must first spend the argon2
		// cost so that response time can't distinguish "user not found",
		// "OIDC-only account", and "wrong password" — that differential
		// is a username-enumeration oracle.
		u, hash, err := l.fetchUser(req.Context(), body.Username)
		if err != nil || hash == "" {
			if derr := VerifyDummy(req.Context(), body.Password); errors.Is(derr, ErrPasswordBusy) {
				writePasswordBusy(w, req)
				return
			}
			httperr.WriteMessage(w, req, messages.New("server.auth.invalid_credentials", nil))
			return
		}
		ok, err := VerifyPassword(req.Context(), body.Password, hash)
		if errors.Is(err, ErrPasswordBusy) {
			writePasswordBusy(w, req)
			return
		}
		if err != nil || !ok {
			httperr.WriteMessage(w, req, messages.New("server.auth.invalid_credentials", nil))
			return
		}
		perms, err := sessions.LoadPerms(req.Context(), u.ID)
		if err != nil {
			http.Error(w, "session error", http.StatusInternalServerError)
			return
		}
		u.Perms = perms
		// Load preferences so the login response can seed the theme in one
		// round-trip (D3, 2026-09-23) — same data GET /users/me embeds.
		prefs, err := l.db.GetPreferences(req.Context(), u.ID)
		if err != nil {
			http.Error(w, "session error", http.StatusInternalServerError)
			return
		}
		identity := newUserJSON(u, prefs)
		identity.AccessResetNotice, err = AccessResetNotice(req.Context(), l.db.DB, u.ID)
		if err != nil {
			http.Error(w, "session error", http.StatusInternalServerError)
			return
		}
		token, csrf, err := sessions.createAtEpoch(req.Context(), u.ID, u.sessionEpoch, reg.validateLocalSignIn)
		if errors.Is(err, errSignInPolicyChanged) {
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login method disabled"))
			return
		}
		if errors.Is(err, errSessionInvalid) {
			httperr.WriteMessage(w, req, messages.New("server.auth.invalid_credentials", nil))
			return
		}
		if err != nil {
			http.Error(w, "session error", http.StatusInternalServerError)
			return
		}
		setSessionCookie(w, token, sessionTTL)
		setCSRFCookie(w, csrf, sessionTTL)
		setLoginDeviceCookie(w, req, body.Username)
		// Attribute the audit row to the user who just signed in; the
		// request itself is unauthenticated, so it would read "anonymous".
		SetActor(req.Context(), u.Username)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(loginResp{User: identity, CSRF: csrf})
	}
}

func (l *Local) fetchUser(ctx context.Context, username string) (*User, string, error) {
	var (
		u    User
		hash sql.NullString
	)
	err := l.db.DB.QueryRowContext(ctx,
		`SELECT id, username, COALESCE(display_name, ''), COALESCE(email, ''), role, COALESCE(pw_hash, ''), session_epoch
		 FROM users u WHERE username = ? AND `+activeAccountSQL,
		username,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &hash, &u.sessionEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", errors.New("no such user")
	}
	if err != nil {
		return nil, "", fmt.Errorf("read local sign-in account: %w", err)
	}
	return &u, hash.String, nil
}

// loginDeviceCookie marks a browser that has signed in to an account
// before. SQLite signs it with a process-local key. PostgreSQL replicas
// share a stored signing key and authenticate the cookie's expiry.
const loginDeviceCookie = "gameplane_login_device"

// loginDeviceTTL is how long a browser stays known after a sign-in.
const loginDeviceTTL = 30 * 24 * 60 * 60 // seconds

var loginDeviceKey = func() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return b
}()

func loginDeviceToken(username string, key []byte) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(username))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// knownLoginDevice reports whether the request carries a valid login-device
// cookie for username.
func knownLoginDevice(req *http.Request, username string) bool {
	c, err := req.Cookie(loginDeviceCookie)
	if err != nil {
		return false
	}
	return validDeviceCookie(req.Context(), username, c.Value)
}

func setLoginDeviceCookie(w http.ResponseWriter, req *http.Request, username string) {
	http.SetCookie(w, &http.Cookie{
		Name:     loginDeviceCookie,
		Value:    issueDeviceCookie(req.Context(), username),
		Path:     "/auth/login",
		MaxAge:   loginDeviceTTL,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}
