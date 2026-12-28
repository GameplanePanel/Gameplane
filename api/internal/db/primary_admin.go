package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/signin"
)

// ErrLastPrimaryAdmin is returned when a manual administrative change would
// leave the installation without a usable primary administrator.
var ErrLastPrimaryAdmin = errors.New("the last primary administrator must retain an enabled sign-in method")

// ErrLastUsableManager protects delegated management when a prior authoritative
// sign-in already removed the last primary administrator.
var ErrLastUsableManager = errors.New("the last user manager must retain an enabled sign-in method")

// SignInProvider is the shared sign-in provider representation.
type SignInProvider = signin.Provider

// ParseSignInProviders decodes a persisted row without applying fresh-install defaults.
func ParseSignInProviders(raw string, helmPresent bool) ([]SignInProvider, error) {
	cfg, err := signin.Parse(raw, helmPresent)
	if err != nil {
		return nil, fmt.Errorf("read sign-in providers: %w", err)
	}
	return cfg.Providers, nil
}

// LocalLoginEnabled uses the first explicit local entry. Older installations
// with no such entry keep their default password sign-in method.
func LocalLoginEnabled(providers []SignInProvider) bool {
	for _, p := range providers {
		if p.Kind == "local" {
			return p.Enabled
		}
	}
	// An empty list can only designate a Helm-only installation. The
	// caller handles a missing row before interpreting any provider list.
	return len(providers) > 0
}

// InstallTimeSignIn reports whether a sign-in method is configured outside the
// database: Helm OIDC or JWT authentication. The stored provider list may then
// be empty or fully disabled.
func (s *Store) InstallTimeSignIn() bool {
	return s != nil && (s.HelmOIDCIssuer != "" || s.JWTIssuer != "")
}

// EnabledSignIns reads the effective local and OIDC methods in the caller's
// transaction, including the install-time OIDC and JWT issuers.
func (s *Store) EnabledSignIns(ctx context.Context, q Reader) (bool, map[string]bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM config WHERE key = 'auth'").Scan(&raw)
	issuers := make(map[string]bool)
	if s.HelmOIDCIssuer != "" {
		issuers[s.HelmOIDCIssuer] = true
	}
	if s.JWTIssuer != "" {
		issuers[s.JWTIssuer] = true
	}
	if errors.Is(err, sql.ErrNoRows) {
		return true, issuers, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("read enabled sign-in methods: %w", err)
	}
	providers, err := ParseSignInProviders(raw, s.InstallTimeSignIn())
	if err != nil {
		return false, nil, fmt.Errorf("decode enabled sign-in methods: %w", err)
	}
	for _, p := range providers {
		if p.Enabled && p.Kind != "local" {
			issuers[p.Issuer] = true
		}
	}
	return LocalLoginEnabled(providers), issuers, nil
}

// UsablePrimaryAdminCount reads the enabled sign-in methods and protected
// admin identities in the caller's user-management transaction. An enabled
// OIDC method must match an actual linked issuer. A pending account or a
// delegated user manager does not provide break-glass panel administration.
func (s *Store) UsablePrimaryAdminCount(ctx context.Context, q Reader) (int, error) {
	state, err := s.ManagementState(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("count usable primary administrators: %w", err)
	}
	return state.primaryAdmins, nil
}

// ManagementState counts distinct users who can sign in and exercise primary
// authority. The older role counts include pending accounts and are retained
// for rejecting removal of the last assigned user-management permission.
type ManagementState struct {
	primaryAdmins int
	managers      map[int64]bool
}

// OnlyManager reports whether id is the sole usable manager.
func (m ManagementState) OnlyManager(id int64) bool {
	return len(m.managers) == 1 && m.managers[id]
}

// ManagementState uses the same binding and wildcard rules as LoadPrimaryPerms.
func (s *Store) ManagementState(ctx context.Context, q Reader) (ManagementState, error) {
	state := ManagementState{managers: make(map[int64]bool)}
	local, issuers, err := s.EnabledSignIns(ctx, q)
	if err != nil {
		return state, fmt.Errorf("check management sign-in methods: %w", err)
	}
	rows, err := q.QueryContext(ctx, `
		SELECT u.id, COALESCE(u.pw_hash, '') <> '', COALESCE(l.issuer, ''), rp.permission
		FROM users u
		JOIN user_role_bindings b ON b.user_id = u.id AND b.role_name = u.role
		JOIN roles r ON r.name = u.role
		JOIN role_permissions rp ON rp.role_name = r.name
		LEFT JOIN oidc_links l ON l.user_id = u.id AND l.subject <> ''
		WHERE u.suspended = 0 AND b.binding_kind = 'primary'
		  AND NOT EXISTS (SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)
		  AND b.cluster = 'local' AND b.namespace = '*' AND `+managerPermission)
	if err != nil {
		return state, fmt.Errorf("read management identities: %w", err)
	}
	defer func() { _ = rows.Close() }()
	admins := make(map[int64]bool)
	for rows.Next() {
		var id int64
		var hasPassword bool
		var issuer, permission string
		if err := rows.Scan(&id, &hasPassword, &issuer, &permission); err != nil {
			return state, fmt.Errorf("read management sign-in method: %w", err)
		}
		if local && hasPassword || issuers[issuer] {
			state.managers[id] = true
			if permission == "*" {
				admins[id] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return state, fmt.Errorf("iterate management sign-in methods: %w", err)
	}
	state.primaryAdmins = len(admins)
	return state, nil
}

// PreserveManagement checks the resulting state before a panel change commits.
func (s *Store) PreserveManagement(ctx context.Context, q Reader, before ManagementState) error {
	if len(before.managers) == 0 {
		return nil
	}
	after, err := s.ManagementState(ctx, q)
	if err != nil {
		return fmt.Errorf("check remaining management access: %w", err)
	}
	if before.primaryAdmins > 0 && after.primaryAdmins == 0 {
		return ErrLastPrimaryAdmin
	}
	if len(after.managers) == 0 {
		return ErrLastUsableManager
	}
	return nil
}
