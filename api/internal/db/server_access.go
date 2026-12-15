package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// initializeServerAccess runs exactly once, inside the transaction that
// records migration 029. Retrying after a crash cannot overwrite a role edit.
func initializeServerAccess(ctx context.Context, tx *sql.Tx, fresh bool) error {
	active := 0
	if fresh {
		active = 1
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO access_reset_state(id,active) VALUES (1,?)", active); err != nil {
		return fmt.Errorf("record installation state: %w", err)
	}
	for _, role := range serveraccess.BaseRoleSeeds() {
		grants, err := json.Marshal(role.Grants)
		if err != nil {
			return fmt.Errorf("encode role %s: %w", role.ID, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO server_access_roles(id,name,grants) VALUES (?,?,?)", role.ID, role.Name, string(grants)); err != nil {
			return fmt.Errorf("seed role %s: %w", role.ID, err)
		}
	}
	return nil
}
