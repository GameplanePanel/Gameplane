package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/i18n/catalog"
	"github.com/GameplanePanel/gameplane/themepkg"
)

// languageListed reports whether a language tag is offered by this release.
// It is a variable so tests can point it at a tag the shipped catalog lists.
var languageListed = catalog.IsListed

// MountUsers registers the user management API handlers.
func MountUsers(r chi.Router, store *db.Store, sessions *auth.SessionStore, clusters scope.ClusterLister, auditors ...*audit.Auditor) {
	var aud *audit.Auditor
	if len(auditors) > 0 {
		aud = auditors[0]
	} else {
		aud = audit.New(store)
	}
	h := &userHandler{db: store, sessions: sessions, clusters: clusters, auditor: aud}
	r.Route("/users", func(r chi.Router) {
		r.Get("/", h.list)
		r.Post("/", h.create)
		r.Get("/lookup", h.exactAccount)
		r.Get("/invitations/options", h.invitationOptions)
		r.Post("/{id}/invitation", h.renewAccountInvitation)
		r.Get("/me", h.me)
		r.Get("/me/preferences", h.getPreferences)
		r.Put("/me/preferences", h.putPreferences)
		r.Post("/me/preferences/reset", h.resetPreferences)
		r.Put("/me/language", h.putLanguage)
		r.Delete("/{id}", h.del)
		r.Post("/{id}/disable", h.setSuspended(true))
		r.Get("/{id}/profile", h.profile)
		r.Post("/{id}/enable", h.setSuspended(false))
		r.Patch("/{id}", h.update)
		r.Post("/{id}/reset-password", h.resetPassword)
		// Supplemental namespace and restricted remote-wide grants. The local
		// cluster-wide binding remains the primary role, set via PATCH above.
		r.Get("/{id}/bindings", h.listBindings)
		r.Post("/{id}/bindings", h.addBinding)
		r.Post("/{id}/bindings/preview", h.previewBinding)
		r.Delete("/{id}/bindings/{role}/{namespace}", h.deleteBinding)
		// Personal MCP tokens: /me/* for the caller, /{id}/* for admins.
		mountMCPTokenRoutes(r, sessions, store)
		// Personal SFTP credentials (spec 040): /me/sftp/* for the caller only.
		mountSFTPRoutes(r, sessions, store)
	})
	h.mountScopeRoles(r)
}

type userHandler struct {
	auditor  *audit.Auditor
	db       *db.Store
	sessions *auth.SessionStore
	clusters scope.ClusterLister
}

type userDTO struct {
	Setup             *memberEnrollment `json:"account,omitempty"`
	Enrollment        string            `json:"enrollment,omitempty"`
	AccessResetNotice bool              `json:"accessResetNotice,omitempty"`
	Editable          *bool             `json:"editable,omitempty"`
	ID                int64             `json:"id"`
	Username          string            `json:"username"`
	DisplayName       string            `json:"displayName"`
	Email             string            `json:"email"`
	Role              string            `json:"role"`
	Provider          string            `json:"provider"`
	// RoleSource is where the role came from (spec 034): "sso" (sign-in
	// applies the SSO rules), "sso_pending" (returned to SSO control, applied
	// at the next sign-in) or "manual" (set by hand, kept by sign-in).
	RoleSource string `json:"roleSource"`
	CreatedAt  string `json:"createdAt"`
	// Permissions is the caller's effective permission set, keyed by
	// namespace ("*" = cluster-wide). Populated only on /users/me; it
	// drives the dashboard's can()-based UI gating.
	Permissions map[string][]string `json:"permissions,omitempty"`
	// PermissionsByCluster is the caller's effective permission set partitioned
	// by cluster, allowing the frontend to determine cluster-specific access.
	// Structure is cluster → namespace → sorted []permission. Populated only on
	// /users/me, mirroring the structure returned by SessionStore.LoadPerms.
	// Enables the frontend's can() function to exactly replicate User.Can()
	// without triggering 403 errors on multi-cluster deployments.
	PermissionsByCluster map[string]map[string][]string `json:"permissionsByCluster,omitempty"`
	// Preferences is the caller's theme/styling preferences. Populated only
	// on /users/me so the dashboard can apply the theme without a second
	// round-trip on boot (contracts/user-preferences-api.md §1.4).
	Preferences *userPreferencesDTO `json:"preferences,omitempty"`
}

// Pending setup takes precedence even if an old credential survived import.
// The directory, profile and reset handler must agree on that boundary.
const pendingSetupSQL = `EXISTS (SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)`
const localPasswordSQL = `COALESCE(u.pw_hash,'')<>'' AND NOT ` + pendingSetupSQL
const accountProviderSQL = `CASE
	WHEN ` + pendingSetupSQL + ` THEN 'pending'
	WHEN EXISTS (SELECT 1 FROM oidc_links l WHERE l.user_id=u.id) THEN 'oidc'
	WHEN COALESCE(u.pw_hash,'')<>'' THEN 'local'
	ELSE 'pending' END`

// Profiles created without an optional name or email use SQL NULL. Keep the
// same string representation for the directory and the response to an edit.
const accountViewSQL = `SELECT u.id, u.username, COALESCE(u.display_name,''), COALESCE(u.email,''),
	u.role, u.role_source, u.created_at, ` + accountProviderSQL + ` AS provider FROM users u`

func (h *userHandler) list(w http.ResponseWriter, req *http.Request) {
	actor := auth.UserFromContext(req.Context())
	if !panelCan(actor, "users:read") || req.URL.Query().Has("usernamePrefix") {
		if panelCan(actor, "users:list", "users:read") {
			h.directory(w, req)
		} else {
			accountDenied(w, req)
		}
		return
	}
	rows, err := h.db.DB.QueryContext(req.Context(), accountViewSQL+" ORDER BY u.id")
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("read account list: %w", err))
		return
	}
	defer func() { _ = rows.Close() }()
	out := []userDTO{}
	for rows.Next() {
		var u userDTO
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.RoleSource, &u.CreatedAt, &u.Provider); err != nil {
			httperr.Write(w, req, fmt.Errorf("scan account list row: %w", err))
			return
		}
		u.CreatedAt = db.NormalizeTimestamp(u.CreatedAt)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		httperr.Write(w, req, fmt.Errorf("iterate account list: %w", err))
		return
	}
	if err := rows.Close(); err != nil {
		httperr.Write(w, req, fmt.Errorf("close account list: %w", err))
		return
	}
	options, err := accountEnrollmentHints(req.Context(), h.db, h.db.DB, actor, 0)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	for i := range out {
		out[i].Enrollment = options[out[i].ID]
	}
	if isPanelSession(req.Context()) && accountMutationDuty(actor) {
		ctx := withAccountOwners(req.Context())
		editableRoles := map[string]bool{}
		for i := range out {
			u := &out[i]
			editable := actor.ID == u.ID || actor.IsPrimaryAdmin()
			if !editable {
				var known bool
				if editable, known = editableRoles[u.Role]; !known {
					editable, err = panelRoleConveyable(ctx, h.db.DB, u.Role, actor)
					if err != nil {
						httperr.Write(w, req, err)
						return
					}
					editableRoles[u.Role] = editable
				}
				if editable {
					editable, err = accountWithoutWorkloadAccess(ctx, h.db.DB, u.ID, access.Target{})
					if err != nil {
						httperr.Write(w, req, err)
						return
					}
				}
			}
			u.Editable = &editable
		}
	}
	writeJSON(w, out)
}

type createUserReq struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	Role        string `json:"role"`
}

func (h *userHandler) create(w http.ResponseWriter, req *http.Request) {
	if refuseTokenCaller(w, req) {
		return
	}
	var body createUserReq
	if !decodeManualAccount(req.Body, &body) {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	hash, ok := validateManualAccount(w, req, body)
	if !ok {
		return
	}
	tx, err := h.db.BeginUserManagement(req.Context())
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if !authorizeManualAccount(w, req, tx, body) {
		return
	}
	account, err := h.insertManualAccount(req.Context(), tx, body, hash)
	cfg := memberEnrollmentConfig()
	if err == nil && hash == "" {
		account.Setup, ok = (membershipHandler{h.db, h.auditor}).startAccountSetup(w, req, tx, account, nil, cfg)
		if !ok {
			return
		}
	}
	if err == nil {
		var after *primaryAssignment
		after, err = readPrimaryAssignment(req.Context(), tx, account.ID)
		if err == nil {
			err = h.commitPrimary(req, tx, auth.UserFromContext(req.Context()), account.ID, http.StatusOK, "primary:create", nil, after)
		}
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if account.Setup != nil {
		account.Setup.deliver(req.Context(), h.db, cfg, account.Username)
		w.Header().Set("Cache-Control", "no-store")
	}
	writeJSON(w, account)
}

func validateManualAccount(w http.ResponseWriter, req *http.Request, body createUserReq) (string, bool) {
	if !identifierRE.MatchString(body.Username) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_username", nil))
		return "", false
	}
	if body.Email != "" && !bareEmail(body.Email) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_email", nil))
		return "", false
	}
	var hash string
	if body.Password != "" {
		if len(body.Password) < auth.MinPasswordLen {
			httperr.WriteMessage(w, req, messages.New("server.users.password_too_short", nil))
			return "", false
		}
		h2, err := auth.HashPassword(req.Context(), body.Password)
		if err != nil {
			if auth.WriteIfPasswordBusy(w, req, err) {
				return "", false
			}
			httperr.Write(w, req, err)
			return "", false
		}
		hash = h2
	}
	return hash, true
}

func authorizeManualAccount(w http.ResponseWriter, req *http.Request, tx *sql.Tx, body createUserReq) bool {
	actor, allowed := primaryActor(w, req, tx)
	if !allowed {
		return false
	}
	if !manualAccountDuties(actor, body.Role, body.Password != "") {
		return accountDenied(w, req)
	}
	if ok, err := (db.Roles{Reader: tx}).PanelRoleExists(req.Context(), body.Role); err != nil {
		httperr.Write(w, req, err)
		return false
	} else if !ok {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_role", nil))
		return false
	}
	if !panelRoleWithinCeiling(w, req, tx, body.Role, actor) {
		return false
	}
	return true
}

func (h *userHandler) insertManualAccount(ctx context.Context, tx *sql.Tx, body createUserReq, hash string) (userDTO, error) {
	// RETURNING id instead of LastInsertId: pgx's database/sql driver has
	// no LastInsertId, and both SQLite and Postgres support RETURNING.
	var id int64
	var createdAt string
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO users(username, display_name, email, role, pw_hash) VALUES (?, ?, ?, ?, ?) RETURNING id, created_at`,
		body.Username, body.DisplayName, body.Email, body.Role, nullable(hash),
	).Scan(&id, &createdAt); err != nil {
		return userDTO{}, fmt.Errorf("insert manual account: %w", err)
	}
	// Mirror the primary role into a cluster-wide ("*") role binding so
	// RBAC resolves the new user's permissions. Without this the user has
	// no effective permissions at all.
	if err := h.db.SetClusterRoleBinding(ctx, tx, id, scope.DefaultCluster, body.Role); err != nil {
		return userDTO{}, fmt.Errorf("set manual account primary role: %w", err)
	}
	provider := "pending"
	if hash != "" {
		provider = "local"
	}
	return userDTO{
		ID: id, Username: body.Username, DisplayName: body.DisplayName,
		Email: body.Email, Role: body.Role, Provider: provider,
		RoleSource: db.RoleSourceManual,
		CreatedAt:  db.NormalizeTimestamp(createdAt),
	}, nil
}

func (h *userHandler) me(w http.ResponseWriter, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}
	prefs, err := h.db.GetPreferences(req.Context(), u.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	// A caller without a users row (none in production) reads as the
	// column default.
	source, err := h.db.RoleSource(req.Context(), u.ID)
	if errors.Is(err, sql.ErrNoRows) {
		source = db.RoleSourceManual
	} else if err != nil {
		httperr.Write(w, req, err)
		return
	}
	notice, err := auth.AccessResetNotice(req.Context(), h.db.DB, u.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	prefsDTO := preferencesDTO(prefs)
	h.attachInstalledTheme(req.Context(), u.ID, prefsDTO, prefs)
	writeJSON(w, userDTO{
		ID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
		Email: u.Email, Role: u.Role, RoleSource: source, Permissions: auth.PermsToJSON(u.Perms),
		PermissionsByCluster: auth.PermsByClusterToJSON(u.Perms),
		AccessResetNotice:    notice,
		Preferences:          prefsDTO,
	})
}

// customColorsDTO is the optional custom color pair applied when the base
// mode is custom_colors.
type customColorsDTO struct {
	Accent  string `json:"accent"`
	Surface string `json:"surface"`
}

// userPreferencesDTO is the API shape of a user's theme/styling preferences
// (contracts/user-preferences-api.md §1).
type userPreferencesDTO struct {
	ThemeType        string           `json:"themeType"`
	PresetID         string           `json:"presetId"`
	AppearanceMode   string           `json:"appearanceMode"`
	CustomColors     *customColorsDTO `json:"customColors"`
	CustomCSSEnabled bool             `json:"customCssEnabled"`
	CustomCSS        *string          `json:"customCss"`
	// Language is the user's saved language tag, null when the user follows
	// the instance default. It is set through PUT /users/me/language.
	Language  *string `json:"language"`
	UpdatedAt string  `json:"updatedAt"`
	// InstalledThemeID is the selected installed theme (spec 043), null unless
	// themeType is "installed". InstalledTheme carries that theme's tokens, CSS
	// and version, so the dashboard renders it without another request.
	InstalledThemeID *int64                 `json:"installedThemeId"`
	InstalledTheme   *installedThemeRenders `json:"installedTheme,omitempty"`
}

// installedThemeRenders is the rendering part of the selected installed theme.
type installedThemeRenders struct {
	Tokens  json.RawMessage `json:"tokens"`
	CSS     *string         `json:"css"`
	Version string          `json:"version"`
}

// attachInstalledTheme adds the rendered installed theme to dto when the
// preferences select one. A missing or unreadable row leaves dto without it.
func (h *userHandler) attachInstalledTheme(ctx context.Context, userID int64, dto *userPreferencesDTO, p db.UserPreferences) {
	if p.ThemeType != "installed" || p.InstalledThemeID == nil {
		return
	}
	t, err := h.db.GetInstalledTheme(ctx, userID, *p.InstalledThemeID)
	if err != nil {
		slog.Warn("load selected installed theme", "err", err, "user", userID)
		return
	}
	dto.InstalledTheme = &installedThemeRenders{
		Tokens:  rawJSONOrDefault(t.Tokens, "{}"),
		CSS:     t.CSS,
		Version: t.Version,
	}
}

func preferencesDTO(p db.UserPreferences) *userPreferencesDTO {
	out := &userPreferencesDTO{
		ThemeType:        p.ThemeType,
		PresetID:         p.PresetID,
		AppearanceMode:   p.AppearanceMode,
		CustomCSSEnabled: p.CustomCSSEnabled,
		CustomCSS:        p.CustomCSS,
		Language:         p.Language,
		UpdatedAt:        p.UpdatedAt,
		InstalledThemeID: p.InstalledThemeID,
	}
	if p.CustomAccent != nil || p.CustomSurface != nil {
		out.CustomColors = &customColorsDTO{}
		if p.CustomAccent != nil {
			out.CustomColors.Accent = *p.CustomAccent
		}
		if p.CustomSurface != nil {
			out.CustomColors.Surface = *p.CustomSurface
		}
	}
	return out
}

// sanitizeCustomCSS applies the FR-013 rules to a submitted stylesheet,
// returning "" when the CSS is acceptable or a caller-safe message naming
// the offending rule. It rejects oversized payloads, @import rules,
// external url() references (absolute http(s) or protocol-relative, remote
// fonts included) while allowing inline data: URIs, unbalanced braces,
// anything smuggling HTML <style>/<script> delimiters, CSS escapes, and any
// other absolute or protocol-relative reference (image-set, src()). The
// rules live in themepkg.SanitizeCSS (shared with theme packages).
func sanitizeCustomCSS(css string) string {
	if p, ok := themepkg.SanitizeCSS(css); !ok {
		return "customCss rejected: " + p.Detail
	}
	return ""
}

func (h *userHandler) getPreferences(w http.ResponseWriter, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}
	prefs, err := h.db.GetPreferences(req.Context(), u.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	dto := preferencesDTO(prefs)
	h.attachInstalledTheme(req.Context(), u.ID, dto, prefs)
	writeJSON(w, dto)
}

// updatePreferencesReq carries a PUT merge: nil means "leave unchanged".
// themeType/presetId/appearanceMode/customCssEnabled are required; the
// optional customColors/customCss fields keep their stored values when
// omitted (FR-012 retention — only reset clears them).
type updatePreferencesReq struct {
	ThemeType        *string          `json:"themeType"`
	PresetID         *string          `json:"presetId"`
	AppearanceMode   *string          `json:"appearanceMode"`
	CustomColors     *customColorsReq `json:"customColors"`
	CustomCSSEnabled *bool            `json:"customCssEnabled"`
	CustomCSS        *string          `json:"customCss"`
	// InstalledThemeID selects one of the caller's installed themes. It is
	// required with themeType "installed" and ignored otherwise.
	InstalledThemeID *int64 `json:"installedThemeId"`
}

type customColorsReq struct {
	Accent  *string `json:"accent"`
	Surface *string `json:"surface"`
}

func (h *userHandler) putPreferences(w http.ResponseWriter, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}
	var body updatePreferencesReq
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if body.ThemeType == nil {
		httperr.WriteMessage(w, req, messages.New("server.users.theme_type_required", nil))
		return
	}
	if *body.ThemeType != "preset" && *body.ThemeType != "custom_colors" && *body.ThemeType != "installed" {
		httperr.WriteMessage(w, req, messages.New("server.users.theme_type_invalid", nil))
		return
	}
	if body.PresetID == nil {
		httperr.WriteMessage(w, req, messages.New("server.users.preset_id_required", nil))
		return
	}
	if *body.PresetID != "pink" && *body.PresetID != "legacy" {
		httperr.WriteMessage(w, req, messages.New("server.users.preset_id_invalid", nil))
		return
	}
	if body.AppearanceMode == nil {
		httperr.WriteMessage(w, req, messages.New("server.users.appearance_mode_required", nil))
		return
	}
	if *body.AppearanceMode != "light" && *body.AppearanceMode != "dark" && *body.AppearanceMode != "system" {
		httperr.WriteMessage(w, req, messages.New("server.users.appearance_mode_invalid", nil))
		return
	}
	if body.CustomCSSEnabled == nil {
		httperr.WriteMessage(w, req, messages.New("server.users.custom_css_enabled_required", nil))
		return
	}
	if body.CustomColors != nil {
		if body.CustomColors.Accent != nil && !hexColorRE.MatchString(*body.CustomColors.Accent) {
			httperr.WriteMessage(w, req, messages.New("server.users.custom_accent_invalid", nil))
			return
		}
		if body.CustomColors.Surface != nil && !hexColorRE.MatchString(*body.CustomColors.Surface) {
			httperr.WriteMessage(w, req, messages.New("server.users.custom_surface_invalid", nil))
			return
		}
	}
	if body.CustomCSS != nil {
		if msg := sanitizeCustomCSS(*body.CustomCSS); msg != "" {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New(msg))
			return
		}
	}

	if *body.ThemeType == "installed" && body.InstalledThemeID == nil {
		httperr.WriteMessage(w, req, messages.New("server.users.installed_theme_id_required", nil))
		return
	}

	// FR-012 retention: read the stored row (or defaults), then apply only
	// the fields present in the body. Omitted customColors/customCss ride
	// along with their stored values; an ordinary update can never null them.
	prefs, err := h.db.GetPreferences(req.Context(), u.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	prefs.ThemeType = *body.ThemeType
	prefs.PresetID = *body.PresetID
	prefs.AppearanceMode = *body.AppearanceMode
	prefs.CustomCSSEnabled = *body.CustomCSSEnabled
	if *body.ThemeType == "installed" {
		// The selected theme must be one of the caller's own installed themes;
		// another user's id, or an unknown one, is refused before any write.
		if _, err := h.db.GetInstalledTheme(req.Context(), u.ID, *body.InstalledThemeID); err != nil {
			if errors.Is(err, db.ErrThemeNotFound) {
				httperr.WriteMessage(w, req, messages.New("server.users.installed_theme_not_found", nil))
				return
			}
			httperr.Write(w, req, err)
			return
		}
		prefs.InstalledThemeID = body.InstalledThemeID
	} else {
		prefs.InstalledThemeID = nil
	}
	if body.CustomColors != nil {
		if body.CustomColors.Accent != nil {
			prefs.CustomAccent = body.CustomColors.Accent
		}
		if body.CustomColors.Surface != nil {
			prefs.CustomSurface = body.CustomColors.Surface
		}
	}
	if body.CustomCSS != nil {
		prefs.CustomCSS = body.CustomCSS
	}
	saved, err := h.db.UpsertPreferences(req.Context(), u.ID, prefs)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	savedDTO := preferencesDTO(saved)
	h.attachInstalledTheme(req.Context(), u.ID, savedDTO, saved)
	writeJSON(w, savedDTO)
}

// resetPreferencesReq carries the optional preset/appearance to restore;
// nil fields default to the user's current values.
type resetPreferencesReq struct {
	PresetID       *string `json:"presetId"`
	AppearanceMode *string `json:"appearanceMode"`
}

func (h *userHandler) resetPreferences(w http.ResponseWriter, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}
	var body resetPreferencesReq
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	// Resolve the target preset/appearance from the body, defaulting to the
	// user's current values when omitted (contracts §1.3).
	prefs, err := h.db.GetPreferences(req.Context(), u.ID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if body.PresetID != nil {
		if *body.PresetID != "pink" && *body.PresetID != "legacy" {
			httperr.WriteMessage(w, req, messages.New("server.users.preset_id_invalid", nil))
			return
		}
		prefs.PresetID = *body.PresetID
	}
	if body.AppearanceMode != nil {
		if *body.AppearanceMode != "light" && *body.AppearanceMode != "dark" && *body.AppearanceMode != "system" {
			httperr.WriteMessage(w, req, messages.New("server.users.appearance_mode_invalid", nil))
			return
		}
		prefs.AppearanceMode = *body.AppearanceMode
	}
	saved, err := h.db.ResetPreferences(req.Context(), u.ID, prefs.PresetID, prefs.AppearanceMode)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	// Reset clears styling only; the saved language is kept.
	saved.Language = prefs.Language
	writeJSON(w, preferencesDTO(saved))
}

// languageReq is the PUT /users/me/language body. Language is kept raw so a
// missing key (an error) can be told apart from an explicit null (clear).
type languageReq struct {
	Language json.RawMessage `json:"language"`
}

// putLanguage stores the user's language choice. A null clears it back to
// the instance default. A non-null tag must be one this release offers.
func (h *userHandler) putLanguage(w http.ResponseWriter, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}
	var body languageReq
	dec := json.NewDecoder(req.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("bad request"))
		return
	}
	if len(body.Language) == 0 {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("language is required"))
		return
	}
	var language *string
	if string(body.Language) != "null" {
		var tag string
		if err := json.Unmarshal(body.Language, &tag); err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("language must be a string or null"))
			return
		}
		if !languageListed(tag) {
			httperr.WriteMessage(w, req, messages.New("server.i18n.unknown_language", map[string]any{"language": tag}))
			return
		}
		language = &tag
	}
	if err := h.db.SetLanguage(req.Context(), u.ID, language); err != nil {
		httperr.Write(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *userHandler) del(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	u := auth.UserFromContext(req.Context())
	if u != nil && u.ID == id {
		httperr.WriteMessage(w, req, messages.New("server.users.cannot_delete_self", nil))
		return
	}
	ctx := withAccountOwners(req.Context())
	req = req.WithContext(ctx)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	roles := db.Roles{Reader: tx}
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return
	}
	if !panelCan(actor, "users:manage", "users:delete") || !panelCan(actor, "users:read", "users:profile:read") {
		accountDenied(w, req)
		return
	}
	if !allowTargetChangeAs(w, req, tx, id, actor) {
		return
	}
	// Don't delete the last user who can manage users.
	if managesNow, err := roles.UserManagesUsers(ctx, id); err != nil {
		httperr.Write(w, req, err)
		return
	} else if managesNow {
		count, err := roles.UserManagerCount(ctx)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if count <= 1 {
			httperr.WriteMessage(w, req, messages.New("server.users.cannot_delete_last_manager", nil))
			return
		}
	}
	// Revoke account access and close pending reset reviews in the same
	// transaction as the deletion audit. Retain all prior review decisions.
	before, err := h.db.ManagementState(ctx, tx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	prior, err := readPrimaryAssignment(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := h.db.DeleteUserAsTx(ctx, tx, id, actor.ID); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !h.preserveAdmin(w, req, tx, before) {
		return
	}
	if err := h.commitPrimary(req, tx, actor, id, http.StatusNoContent, "primary:remove", prior, nil); err != nil {
		httperr.Write(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// updateUserReq carries optional updates. nil means "leave unchanged"
// — pointer-vs-empty-string lets a caller clear an email by sending
// "" without ambiguity.
type updateUserReq struct {
	DisplayName *string `json:"displayName,omitempty"`
	Email       *string `json:"email,omitempty"`
	Role        *string `json:"role,omitempty"`
	// RoleSource "sso" returns an SSO user to SSO control (spec 034, OD-6):
	// the source becomes sso_pending and the role stays until the user's
	// next sign-in applies the rules. It cannot be combined with Role.
	RoleSource *string `json:"roleSource,omitempty"`
}

func (h *userHandler) update(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	var body *updateUserReq
	if !strictJSONBody(w, req, &body, 1<<20) || body == nil {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if body.Email != nil && *body.Email != "" && !bareEmail(*body.Email) {
		httperr.WriteMessage(w, req, messages.New("server.users.invalid_email", nil))
		return
	}
	if body.RoleSource != nil {
		if *body.RoleSource != db.RoleSourceSSO {
			httperr.WriteMessage(w, req, messages.New("server.users.role_source_invalid", nil))
			return
		}
		if body.Role != nil {
			httperr.WriteMessage(w, req, messages.New("server.users.role_source_with_role", nil))
			return
		}
	}
	ctx := withAccountOwners(req.Context())
	req = req.WithContext(ctx)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	roles := db.Roles{Reader: tx}
	// Authorize role changes under the same writer lock as the update.
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return
	}
	if !panelCan(actor, "users:profile:read", "users:read") {
		accountDenied(w, req)
		return
	}
	var prior *primaryAssignment
	if body.Role != nil || body.RoleSource != nil {
		if !panelCan(actor, "users:assignRole", "users:manage") || !panelCan(actor, "roles:read") {
			accountDenied(w, req)
			return
		}
		if (body.DisplayName != nil || body.Email != nil) && !panelCan(actor, "users:edit", "users:manage") {
			accountDenied(w, req)
			return
		}
		prior, err = readPrimaryAssignment(ctx, tx, id)
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
			return
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !panelRoleWithinCeiling(w, req, tx, prior.Role, actor) {
			return
		}
	} else if !panelCan(actor, "users:edit", "users:manage") {
		accountDenied(w, req)
		return
	}
	if body.Role != nil {
		if ok, err := roles.PanelRoleExists(ctx, *body.Role); err != nil {
			httperr.Write(w, req, err)
			return
		} else if !ok {
			httperr.WriteMessage(w, req, messages.New("server.users.invalid_role", nil))
			return
		}
	}
	if !allowTargetChangeAs(w, req, tx, id, actor) {
		return
	}
	if body.Role != nil && !panelRoleWithinCeiling(w, req, tx, *body.Role, actor) {
		return
	}
	caller := auth.UserFromContext(ctx)
	if body.Role != nil {
		newGrantsManage, err := roles.RoleGrantsUserManagement(ctx, *body.Role)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		selfChanging := caller != nil && caller.ID == id && *body.Role != caller.Role
		// Safety net: don't let a user strip their own ability to manage
		// users (the generalization of the old "don't demote yourself out
		// of admin" guard) — someone else must do it.
		if selfChanging && !newGrantsManage {
			httperr.WriteMessage(w, req, messages.New("server.users.cannot_remove_own_management", nil))
			return
		}
		// System-wide safety net: never demote the last user who can manage
		// users, or the cluster loses all user administration.
		if !newGrantsManage {
			if managesNow, err := roles.UserManagesUsers(ctx, id); err != nil {
				httperr.Write(w, req, err)
				return
			} else if managesNow {
				count, err := roles.UserManagerCount(ctx)
				if err != nil {
					httperr.Write(w, req, err)
					return
				}
				if count <= 1 {
					httperr.WriteMessage(w, req, messages.New("server.users.cannot_demote_last_manager", nil))
					return
				}
			}
		}
	}
	if body.RoleSource != nil {
		// Read in the user-management transaction, so the check and the
		// write below are serialized with role changes and sign-in resyncs.
		linked, err := hasSSOLink(ctx, tx, id)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !linked {
			if ok, err := userExists(ctx, tx, id); err != nil {
				httperr.Write(w, req, err)
				return
			} else if !ok {
				httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
				return
			}
			httperr.WriteMessage(w, req, messages.New("server.users.role_source_not_sso", nil))
			return
		}
	}

	if body.Role != nil || body.RoleSource != nil || body.Email != nil {
		// Changing the recipient or authority cancels the old secret, even
		// when another edit later restores the original values.
		if _, err := tx.ExecContext(ctx, `UPDATE member_account_invitations SET token_hash=NULL, expires_at=0
			WHERE user_id=? AND (primary_role<>COALESCE(?, primary_role) OR email<>COALESCE(?, email) OR ?)`,
			id, body.Role, body.Email, body.RoleSource != nil); err != nil {
			httperr.Write(w, req, fmt.Errorf("revoke pending account setup: %w", err))
			return
		}
	}
	if body.DisplayName != nil {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET display_name = ?, updated_at = ? WHERE id = ?`,
			*body.DisplayName, db.NowTimestamp(), id); err != nil {
			httperr.Write(w, req, fmt.Errorf("update account display name: %w", err))
			return
		}
	}
	if body.Email != nil {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET email = ?, updated_at = ? WHERE id = ?`,
			*body.Email, db.NowTimestamp(), id); err != nil {
			httperr.Write(w, req, fmt.Errorf("update account email: %w", err))
			return
		}
	}
	if body.Role != nil {
		// Keep sessions active. Requests reload permissions and streams revalidate them.
		before, err := h.db.ManagementState(ctx, tx)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET role = ?, updated_at = ? WHERE id = ?`,
			*body.Role, db.NowTimestamp(), id)
		if err != nil {
			httperr.Write(w, req, fmt.Errorf("update account role: %w", err))
			return
		}
		n, err := res.RowsAffected()
		if err != nil {
			httperr.Write(w, req, fmt.Errorf("count updated account roles: %w", err))
			return
		}
		if n == 0 {
			http.Error(w, "user not found", http.StatusNotFound)
			return
		}
		// Keep the cluster-wide ("*") role binding in sync with the primary
		// role; per-namespace bindings are left untouched.
		if err := h.db.SetClusterRoleBinding(ctx, tx, id, scope.DefaultCluster, *body.Role); err != nil {
			httperr.Write(w, req, err)
			return
		}
		// A role set through this API is set by hand: sign-in keeps it
		// (FR-010), also when the value did not change.
		if err := h.db.SetRoleSource(ctx, tx, id, db.RoleSourceManual); err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !h.preserveAdmin(w, req, tx, before) {
			return
		}
	}
	if body.RoleSource != nil {
		// Back to SSO control: the role stays until the next sign-in
		// applies the rules (OD-6), so sessions are left alone.
		if err := h.db.SetRoleSource(ctx, tx, id, db.RoleSourceSSOPending); err != nil {
			httperr.Write(w, req, err)
			return
		}
	}
	if prior != nil {
		var after *primaryAssignment
		after, err = readPrimaryAssignment(ctx, tx, id)
		if err == nil {
			err = h.commitPrimary(req, tx, actor, id, http.StatusOK, "primary:assign", prior, after)
		}
	} else {
		err = tx.Commit()
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	out, err := h.fetchByID(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
			return
		}
		httperr.Write(w, req, err)
		return
	}
	if !panelCan(actor, "users:read") {
		writeJSON(w, map[string]any{"id": out.ID, "username": out.Username, "displayName": out.DisplayName, "email": out.Email})
		return
	}
	writeJSON(w, out)
}

type resetPasswordReq struct {
	Password string `json:"password"`
}

func (h *userHandler) resetPassword(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	var body resetPasswordReq
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if len(body.Password) < auth.MinPasswordLen {
		httperr.WriteMessage(w, req, messages.New("server.users.password_too_short", nil))
		return
	}
	if refuseTokenCaller(w, req) {
		return
	}
	hash, err := auth.HashPassword(req.Context(), body.Password)
	if err != nil {
		if auth.WriteIfPasswordBusy(w, req, err) {
			return
		}
		httperr.Write(w, req, err)
		return
	}
	// Force the target user to re-authenticate under the new credential.
	// Bumping session_epoch invalidates every session issued before this
	// reset, including one a concurrent login that verified the old password
	// is still creating; deleting the rows in the same transaction is cleanup.
	ctx := withAccountOwners(req.Context())
	req = req.WithContext(ctx)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, ok := primaryActor(w, req, tx)
	if !ok {
		return
	}
	if !panelCan(actor, "users:manage", "users:resetPassword") || !panelCan(actor, "users:read", "users:profile:read") {
		accountDenied(w, req)
		return
	}
	if !allowTargetChangeAs(w, req, tx, id, actor) {
		return
	}
	var local bool
	err = tx.QueryRowContext(ctx, "SELECT "+localPasswordSQL+" FROM users u WHERE u.id=?", id).Scan(&local)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("read password reset eligibility: %w", err))
		return
	}
	if !local {
		accountDenied(w, req)
		return
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET pw_hash = ?, session_epoch = session_epoch + 1, updated_at = ? WHERE id = ?`,
		hash, db.NowTimestamp(), id)
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("reset account password: %w", err))
		return
	}
	n, err := res.RowsAffected()
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("count reset passwords: %w", err))
		return
	}
	if n == 0 {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err := h.sessions.DeleteForUserWith(ctx, tx, id); err != nil {
		httperr.Write(w, req, err)
		return
	}
	// SFTP keys and the SFTP password are separate credentials that
	// session_epoch does not cover.
	if err := h.sessions.DeleteSFTPCredentials(ctx, tx, id); err != nil {
		httperr.Write(w, req, err)
		return
	}
	if err := tx.Commit(); err != nil {
		httperr.Write(w, req, fmt.Errorf("commit account password reset: %w", err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func userExists(ctx context.Context, q db.Reader, id int64) (bool, error) {
	var x int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM users WHERE id = ?`, id).Scan(&x)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check account existence: %w", err)
	}
	return true, nil
}

// hasSSOLink reports whether the user signs in through an SSO provider,
// that is, has an oidc_links row.
func hasSSOLink(ctx context.Context, q db.Reader, id int64) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM oidc_links WHERE user_id = ?`, id).Scan(&n); err != nil {
		return false, fmt.Errorf("check sso link: %w", err)
	}
	return n > 0, nil
}

func (h *userHandler) fetchByID(ctx context.Context, id int64) (userDTO, error) {
	var u userDTO
	err := h.db.DB.QueryRowContext(ctx, accountViewSQL+" WHERE u.id = ?", id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.RoleSource, &u.CreatedAt, &u.Provider)
	if err != nil {
		return u, fmt.Errorf("read account by ID: %w", err)
	}
	u.CreatedAt = db.NormalizeTimestamp(u.CreatedAt)
	return u, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
