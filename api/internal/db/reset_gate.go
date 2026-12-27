package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrResetRequired prevents reset-aware processes from serving an upgraded
// installation until the operator has fenced the old release and activated it.
var ErrResetRequired = errors.New("per-server access cutover required; run access-reset dry-run and activate under maintenance")

// BeginAccessReset keeps the migration locks through activation, including
// the final audit write. Old readers never see the rebuilt bindings between
// two commits. SQLite starts an immediate writer transaction. PostgreSQL
// also refuses to migrate while a legacy access table is still in use.
func (s *Store) BeginAccessReset(ctx context.Context) (*sql.Tx, error) {
	tx, err := s.beginSerialized(ctx, "gameplane.migrations")
	if err != nil {
		return nil, fmt.Errorf("begin fenced migration: %w", err)
	}
	if s.Driver == "postgres" {
		if _, err := tx.ExecContext(ctx, "LOCK TABLE users,roles,role_permissions,user_role_bindings,audit_events,oidc_links,config,sessions,api_tokens,share_links IN ACCESS EXCLUSIVE MODE NOWAIT"); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("lock legacy access tables under maintenance: %w", err)
		}
	}
	if err := s.migrate(ctx, tx); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("migrate fenced database: %w", err)
	}
	if s.Driver == "postgres" {
		// Older predecessors do not have these tables until migration.
		// Hold the initial access state stable from inspection through commit.
		if _, err := tx.ExecContext(ctx, `LOCK TABLE management_objects,management_key_state,
			mcp_tokens,sftp_passwords,sftp_ssh_keys,sftp_service_tokens,sftp_cluster_endpoints,sftp_sessions,
			access_reset_state,access_reset_review,server_access_roles,deleted_server_role_ids,
			workload_role_scopes,workload_role_inheritance,workload_permission_targets,workload_preview_receipts,
			server_access_memberships,server_access_member_roles,access_blocks,access_owner_transfer_journal,
			access_template_reviews,access_template_permissions,access_template_contributions,
			access_template_role_permissions,access_template_suspensions,access_template_observations,
			member_account_invitations,audit_scope_targets IN ACCESS EXCLUSIVE MODE NOWAIT`); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("lock credential and access tables under maintenance: %w", err)
		}
	}
	return tx, nil
}

// ResetSchema reports whether a database is fresh or contains the reset schema.
func (s *Store) ResetSchema(ctx context.Context, q Reader) (fresh, migrated bool, err error) {
	query := "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'"
	if s.Driver == "postgres" {
		query = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=current_schema() AND table_name='schema_migrations'"
	}
	var n int
	if err = q.QueryRowContext(ctx, query).Scan(&n); err != nil {
		return false, false, fmt.Errorf("locate schema migrations table: %w", err)
	}
	if n == 0 {
		return true, false, nil
	}
	if err = q.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&n); err != nil {
		return false, false, fmt.Errorf("count applied migrations: %w", err)
	}
	if n == 0 {
		return true, false, nil
	}
	migrated, err = migrationApplied(ctx, q, "029_server_access.sql")
	if err != nil {
		return false, false, fmt.Errorf("read server access migration marker: %w", err)
	}
	return false, migrated, nil
}

// PrepareServing migrates fresh and already activated installations. An old
// database remains readable by its old binaries until the fenced command.
func (s *Store) PrepareServing(ctx context.Context) error {
	fresh, migrated, err := s.ResetSchema(ctx, s.DB)
	if err != nil {
		return fmt.Errorf("check access cutover: %w", err)
	}
	if !fresh {
		if !migrated {
			return ErrResetRequired
		}
		var active int
		if err := s.DB.QueryRowContext(ctx, "SELECT active FROM access_reset_state WHERE id=1").Scan(&active); err != nil {
			return fmt.Errorf("read access reset state: %w", err)
		}
		if active != 1 {
			return ErrResetRequired
		}
	}
	return s.Migrate(ctx)
}

// OpenInspection opens an existing SQLite file without adoption, file creation
// or configured write pragmas. PostgreSQL reports use a read-only transaction.
func OpenInspection(ctx context.Context, driver, dsn string) (*Store, error) {
	if driver == "postgres" {
		return openPostgres(ctx, dsn, 0)
	}
	if driver != "sqlite" {
		return nil, fmt.Errorf("unknown inspection driver %q", driver)
	}
	path := sqlitePath(dsn)
	if path == "" {
		return nil, errors.New("inspection requires an existing SQLite database file")
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("open SQLite database for inspection: %w", err)
	}
	conn.SetMaxOpenConns(1)
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ping SQLite database for inspection: %w", err)
	}
	return &Store{DB: conn, Driver: driver}, nil
}
