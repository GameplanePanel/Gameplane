package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

// Each projection includes the pre-cutover primary key. Keep only hashes
// of expected rows, never a second set of credentials or the whole audit log.
type postgresPolicyTable struct {
	columns []string
	rows    map[[sha256.Size]byte]bool
}

type postgresBackup struct {
	schema, version string
	policy          map[string]postgresPolicyTable
}

// Bind the report digest and every expected row to the same SQL snapshot.
// Matching the raw assignments also covers roles with no current primary
// users and password resets that do not advance the audit chain.
func expectedPostgresBackup(ctx context.Context, live *db.Store, fence reset.Fence, scopes []reset.Scope) (postgresBackup, error) {
	var want postgresBackup
	tx, err := live.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return want, fmt.Errorf("begin PostgreSQL backup inspection: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, "SELECT quote_ident(current_schema()),MAX(version) FROM schema_migrations").Scan(&want.schema, &want.version); err != nil {
		return want, fmt.Errorf("inspect live PostgreSQL schema: %w", err)
	}
	_, migrated, err := live.ResetSchema(ctx, tx)
	if err != nil {
		return want, fmt.Errorf("inspect live PostgreSQL cutover state: %w", err)
	}
	if migrated {
		want.version = "" // An interrupted activation can have a newer live schema.
		done, err := fence.AlreadyActivated(ctx, tx)
		if err != nil {
			return want, fmt.Errorf("check prior PostgreSQL activation: %w", err)
		}
		if done {
			return want, nil
		}
	}
	if _, err := fence.VerifySnapshot(ctx, tx, migrated, scopes); err != nil {
		return want, fmt.Errorf("verify PostgreSQL policy digest: %w", err)
	}
	want.policy, err = postgresPolicy(ctx, tx)
	if err != nil {
		return want, fmt.Errorf("read PostgreSQL backup expectations: %w", err)
	}
	return want, nil
}

func postgresPolicy(ctx context.Context, q db.Reader) (map[string]postgresPolicyTable, error) {
	hasSource, err := db.HasMigration(ctx, q, "022_user_role_source.sql")
	if err != nil {
		return nil, fmt.Errorf("inspect account role source migration: %w", err)
	}
	users := "SELECT id,username,role,pw_hash FROM users"
	if hasSource {
		users = "SELECT id,username,role,pw_hash,session_epoch,role_source FROM users"
	} else if hasEpoch, err := db.HasMigration(ctx, q, "019_session_epoch.sql"); err != nil {
		return nil, fmt.Errorf("inspect session epoch migration: %w", err)
	} else if hasEpoch {
		users = "SELECT id,username,role,pw_hash,session_epoch FROM users"
	}
	if hasLogin, err := db.HasMigration(ctx, q, "027_sftp_login_name.sql"); err != nil {
		return nil, fmt.Errorf("inspect SFTP login migration: %w", err)
	} else if hasLogin {
		users = "SELECT id,username,role,pw_hash,session_epoch,role_source,sftp_username FROM users"
	}
	queries, err := reset.LegacyCredentialQueries(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("inspect PostgreSQL credentials: %w", err)
	}
	queries["users"] = users
	queries["roles"] = "SELECT name,builtin FROM roles"
	queries["role_permissions"] = "SELECT role_name,permission FROM role_permissions"
	queries["user_role_bindings"] = "SELECT user_id,role_name,cluster,namespace FROM user_role_bindings"
	tables := make(map[string]postgresPolicyTable)
	for name, query := range queries {
		table, err := postgresPolicyRows(ctx, q, query)
		if err != nil {
			return nil, fmt.Errorf("inspect backup policy table %s: %w", name, err)
		}
		tables[name] = table
	}
	return tables, nil
}

// Match pg_dump's default COPY TO text encoding. A literal backslash in
// "\N" is escaped, unlike a SQL NULL. No dump data becomes executable SQL.
var copyEscape = strings.NewReplacer(
	"\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r",
	"\b", "\\b", "\f", "\\f", "\v", "\\v",
)

func copyRowDigest(fields ...string) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.Join(fields, "\t")))
}

func postgresPolicyRows(ctx context.Context, q db.Reader, query string) (postgresPolicyTable, error) {
	t := postgresPolicyTable{rows: make(map[[sha256.Size]byte]bool)}
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return t, fmt.Errorf("query access policy: %w", err)
	}
	defer func() { _ = rows.Close() }()
	t.columns, err = rows.Columns()
	if err != nil {
		return t, fmt.Errorf("read policy columns: %w", err)
	}
	values := make([]sql.NullString, len(t.columns))
	ptrs := make([]any, len(values))
	fields := make([]string, len(values))
	for i := range values {
		ptrs[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return t, fmt.Errorf("scan policy row: %w", err)
		}
		for i, v := range values {
			fields[i] = "\\N"
			if v.Valid {
				fields[i] = copyEscape.Replace(v.String)
			}
		}
		key := copyRowDigest(fields...)
		if t.rows[key] {
			return t, errors.New("ambiguous legacy access policy rows")
		}
		t.rows[key] = true
	}
	if err := rows.Err(); err != nil {
		return t, fmt.Errorf("read policy rows: %w", err)
	}
	return t, nil
}
