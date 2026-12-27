package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

type personProvider struct {
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
}

type personProfile struct {
	Enrollment     string           `json:"enrollment,omitempty"`
	ID             int64            `json:"id"`
	Username       string           `json:"username"`
	DisplayName    string           `json:"displayName,omitempty"`
	Email          string           `json:"email,omitempty"`
	GivenName      string           `json:"givenName,omitempty"`
	FamilyName     string           `json:"familyName,omitempty"`
	AvatarURL      string           `json:"avatarUrl,omitempty"`
	CreatedAt      string           `json:"createdAt"`
	LastSignInAt   string           `json:"lastSignInAt,omitempty"`
	Suspended      bool             `json:"suspended"`
	Providers      []personProvider `json:"providers"`
	ActiveSessions int              `json:"activeSessions"`
}

type personPrimary struct {
	Role   string `json:"role"`
	Source string `json:"source"`
}

func readPersonProfile(ctx context.Context, tx *sql.Tx, id int64) (personProfile, personPrimary, error) {
	p := personProfile{ID: id, Providers: []personProvider{}}
	var primary personPrimary
	var local bool
	err := tx.QueryRowContext(ctx, `SELECT username, COALESCE(display_name,''), COALESCE(email,''), role, role_source,
		created_at, COALESCE(last_sign_in_at,''), suspended, COALESCE(pw_hash,'') <> '' FROM users WHERE id=?`, id).
		Scan(&p.Username, &p.DisplayName, &p.Email, &primary.Role, &primary.Source,
			&p.CreatedAt, &p.LastSignInAt, &p.Suspended, &local)
	if err != nil {
		return p, primary, fmt.Errorf("read account profile: %w", err)
	}
	p.CreatedAt = db.NormalizeTimestamp(p.CreatedAt)
	p.LastSignInAt = db.NormalizeTimestamp(p.LastSignInAt)
	if local {
		p.Providers = append(p.Providers, personProvider{Kind: "local"})
	}
	if err := p.readOIDCLinks(ctx, tx); err != nil {
		return p, primary, err
	}
	if !p.Suspended {
		p.ActiveSessions, err = activeBrowserSessions(ctx, tx, id)
	}
	return p, primary, err
}

func (p *personProfile) readOIDCLinks(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT issuer, given_name, family_name, picture_url FROM oidc_links WHERE user_id=?
		AND TRIM(issuer)<>'' AND TRIM(subject)<>''
		ORDER BY profile_updated_at DESC, issuer, subject`, p.ID)
	if err != nil {
		return fmt.Errorf("read account identity providers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var issuers []string
	seen := map[string]bool{}
	for rows.Next() {
		var issuer, given, family, picture string
		if err := rows.Scan(&issuer, &given, &family, &picture); err != nil {
			return fmt.Errorf("read linked profile: %w", err)
		}
		if !seen[issuer] {
			seen[issuer] = true
			issuers = append(issuers, issuer)
		}
		if p.GivenName == "" && p.FamilyName == "" {
			p.GivenName, p.FamilyName = given, family
		}
		if p.AvatarURL == "" {
			p.AvatarURL = auth.TrustedProfilePicture(issuer, picture)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read linked profiles: %w", err)
	}
	if len(issuers) == 0 {
		return nil
	}
	raw, ok, err := db.ConfigValueTx(ctx, tx, "auth")
	if err != nil {
		return fmt.Errorf("read provider labels: %w", err)
	}
	var config struct {
		Providers []auth.Provider `json:"providers"`
	}
	labels := map[string]string{}
	if ok && json.Unmarshal([]byte(raw), &config) == nil {
		for _, provider := range config.Providers {
			if provider.Issuer != "" {
				labels[provider.Issuer] = provider.Label()
			}
		}
	}
	for _, issuer := range issuers {
		p.Providers = append(p.Providers, personProvider{Kind: "oidc", Label: labels[issuer]})
	}
	return nil
}

func activeBrowserSessions(ctx context.Context, tx *sql.Tx, id int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.expires_at FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.user_id=? AND s.session_epoch=u.session_epoch AND u.suspended=0
		AND NOT EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)`, id)
	if err != nil {
		return 0, fmt.Errorf("read browser sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	now := time.Now()
	count := 0
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return 0, fmt.Errorf("read browser session expiry: %w", err)
		}
		if expires, err := time.Parse(time.RFC3339, raw); err == nil && expires.After(now) {
			count++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate browser sessions: %w", err)
	}
	return count, nil
}
