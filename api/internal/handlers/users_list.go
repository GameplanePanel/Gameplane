package handlers

import (
	"context"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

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
