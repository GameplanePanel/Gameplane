package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// PanelRoleExists excludes definitions confined to workload scopes. Giving
// one a primary local/* binding would remove its declared target ceiling.
func (r Roles) PanelRoleExists(ctx context.Context, name string) (bool, error) {
	var exists int
	err := r.QueryRowContext(ctx, `
		SELECT 1 FROM roles r
		WHERE r.name = ? AND NOT EXISTS (
			SELECT 1 FROM workload_role_scopes s WHERE s.role_name = r.name
		)`, name).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check panel role: %w", err)
	}
	return true, nil
}

// PanelRoleExists reports whether name can serve as a primary account role.
func (s *Store) PanelRoleExists(ctx context.Context, name string) (bool, error) {
	return (Roles{s.DB}).PanelRoleExists(ctx, name)
}
