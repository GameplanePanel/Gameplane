package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrLastPrimaryAdmin is returned when a manual administrative change would
// leave the installation without a usable primary administrator.
var ErrLastPrimaryAdmin = errors.New("the last primary administrator must retain an enabled sign-in method")

// SignInProvider is the part of an authentication provider that determines
// whether an existing credential can be used.
type SignInProvider struct {
	Kind    string `json:"kind"`
	Issuer  string `json:"issuer"`
	Enabled bool   `json:"enabled"`
}

// LocalLoginEnabled uses the first explicit local entry. Older installations
// with no such entry keep their default password sign-in method.
func LocalLoginEnabled(providers []SignInProvider) bool {
	for _, p := range providers {
		if p.Kind == "local" {
			return p.Enabled
		}
	}
	return true
}

// EnabledSignIns reads the effective local and OIDC methods in the caller's
// transaction, including the install-time issuer.
func (s *Store) EnabledSignIns(ctx context.Context, q Reader) (bool, map[string]bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM config WHERE key = 'auth'").Scan(&raw)
	issuers := make(map[string]bool)
	if s.HelmOIDCIssuer != "" {
		issuers[s.HelmOIDCIssuer] = true
	}
	if errors.Is(err, sql.ErrNoRows) {
		return true, issuers, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("read enabled sign-in methods: %w", err)
	}
	var cfg struct {
		Providers []SignInProvider `json:"providers"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return false, nil, fmt.Errorf("decode enabled sign-in methods: %w", err)
	}
	if len(cfg.Providers) == 0 {
		return false, nil, errors.New("invalid authentication configuration")
	}
	for _, p := range cfg.Providers {
		if p.Enabled && p.Kind != "local" && p.Issuer != "" {
			issuers[p.Issuer] = true
		}
	}
	return LocalLoginEnabled(cfg.Providers), issuers, nil
}

// UsablePrimaryAdminCount reads the enabled sign-in methods and protected
// admin identities in the caller's user-management transaction. An enabled
// OIDC method must match an actual linked issuer. A pending account or a
// delegated user manager does not provide break-glass panel administration.
func (s *Store) UsablePrimaryAdminCount(ctx context.Context, q Reader) (int, error) {
	local, issuers, err := s.EnabledSignIns(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("check primary administrator sign-in methods: %w", err)
	}
	rows, err := q.QueryContext(ctx, `
		SELECT u.id, CASE WHEN COALESCE(u.pw_hash, '') <> '' THEN 1 ELSE 0 END, COALESCE(l.issuer, '')
		FROM users u
		JOIN user_role_bindings b ON b.user_id = u.id AND b.role_name = u.role
		JOIN roles r ON r.name = u.role
		JOIN role_permissions rp ON rp.role_name = r.name
		LEFT JOIN oidc_links l ON l.user_id = u.id
		WHERE u.suspended = 0 AND r.builtin = 1 AND u.role = 'admin' AND rp.permission = '*'
		  AND b.binding_kind = 'primary' AND b.cluster = 'local' AND b.namespace = '*'`)
	if err != nil {
		return 0, fmt.Errorf("read primary admin identities: %w", err)
	}
	defer func() { _ = rows.Close() }()
	usable := make(map[int64]bool)
	for rows.Next() {
		var id int64
		var hasPassword int
		var issuer string
		if err := rows.Scan(&id, &hasPassword, &issuer); err != nil {
			return 0, fmt.Errorf("read primary admin method: %w", err)
		}
		if local && hasPassword == 1 || issuers[issuer] {
			usable[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate primary admin methods: %w", err)
	}
	return len(usable), nil
}

// PreservePrimaryAdmin checks the resulting state before the mutation commits.
func (s *Store) PreservePrimaryAdmin(ctx context.Context, q Reader, before int) error {
	if before == 0 {
		return nil
	}
	after, err := s.UsablePrimaryAdminCount(ctx, q)
	if err != nil {
		return err
	}
	if after == 0 {
		return ErrLastPrimaryAdmin
	}
	return nil
}
