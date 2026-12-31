package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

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
