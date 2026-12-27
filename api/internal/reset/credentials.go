package reset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

const managementObjects = "SELECT kind,namespace,name,uid,version,payload FROM management_objects"

// legacyCredentialQueries lists the durable credential fields present in
// the predecessor schema. Both backup formats compare the same projections.
// Omit usage timestamps and transient sessions, which legitimately expire.
// The digest uses the defaults that migration will assign. A physical
// PostgreSQL COPY comparison must request only columns in the source.
func legacyCredentialQueries(ctx context.Context, q db.Reader, normalize bool) (map[string]string, error) {
	var version string
	if err := q.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&version); err != nil {
		return nil, fmt.Errorf("read credential schema: %w", err)
	}
	queries := map[string]string{
		"config":     "SELECT key,value FROM config WHERE key IN ('auth','authCredentialBindings','modRegistryCredentialBindings')",
		"oidc_links": "SELECT user_id,issuer,subject FROM oidc_links",
		"api_tokens": "SELECT token,user_id FROM api_tokens",
	}
	// A pre-UID link uses its creation second to rule out a new server.
	share := "SELECT id,namespace,server_name,created_by,can_start,token_hash,created_at,expires_at,revoked_at,cluster"
	if version >= "013" {
		share += ",server_uid"
	} else if normalize {
		share += ",''"
	}
	queries["share_links"] = share + " FROM share_links"
	// Standalone credentials live in the panel database. The fenced dump
	// must match the encrypted records and their exact registration targets.
	if version >= "016" {
		queries["management_objects"] = managementObjects
	}
	if version >= "017" {
		queries["management_key_state"] = "SELECT singleton,key_id,previous_key_id FROM management_key_state"
	}
	if version >= "023" {
		queries["mcp_tokens"] = "SELECT id,user_id,digest,session_epoch,expires_at,revoked_at FROM mcp_tokens"
	}
	if version >= "024" {
		queries["sftp_ssh_keys"] = "SELECT id,user_id,public_key,fingerprint FROM sftp_ssh_keys"
		queries["sftp_passwords"] = "SELECT user_id,hash FROM sftp_passwords"
		// Only a chart seed can re-enroll an unbound service token.
		service := "SELECT id,cluster,digest,revoked_at"
		if version >= "026" {
			service += ",seeded"
		} else if normalize {
			service += ",0"
		}
		queries["sftp_service_tokens"] = service + " FROM sftp_service_tokens"
	}
	if version >= "025" {
		queries["sftp_cluster_endpoints"] = "SELECT cluster,address,host_key_fingerprint FROM sftp_cluster_endpoints"
	}
	return queries, nil
}

// FencedCredentialQueries binds the backup to the same audit anchors as the
// live database. Keep the versioned recovery policy independent of retention.
func FencedCredentialQueries(ctx context.Context, q db.Reader, normalize bool) (map[string]string, error) {
	queries, err := legacyCredentialQueries(ctx, q, normalize)
	if err != nil {
		return nil, fmt.Errorf("inspect legacy credential schema: %w", err)
	}
	queries["config"] += " OR key IN ('audit.head','audit.checkpoint')"
	return queries, nil
}

// Hash credentials directly into the report digest. A changed password or
// unused role need not advance the audit head. Normalize migration defaults
// so the fenced input is stable across an interrupted schema upgrade.
func fencedDigest(ctx context.Context, q db.Reader, migrated bool, report Report) (string, error) {
	queries, err := FencedCredentialQueries(ctx, q, true)
	if err != nil {
		return "", fmt.Errorf("inspect fenced credential tables: %w", err)
	}
	epoch, login := "0", "NULL"
	if ok, err := db.HasMigration(ctx, q, "019_session_epoch.sql"); err != nil {
		return "", fmt.Errorf("read epoch migration: %w", err)
	} else if ok {
		epoch = "session_epoch"
	}
	if ok, err := db.HasMigration(ctx, q, "027_sftp_login_name.sql"); err != nil {
		return "", fmt.Errorf("read SFTP login migration: %w", err)
	} else if ok {
		login = "sftp_username"
	}
	// An unclaimed display name is a default SFTP login.
	queries["users"] = "SELECT id,display_name,pw_hash," + epoch + "," + login + " FROM users"
	queries["roles"] = "SELECT name,builtin FROM roles"
	if migrated {
		queries["roles"] += " WHERE name <> '@assigned-servers-only'"
	}
	queries["role_permissions"] = "SELECT role_name,permission FROM role_permissions"
	queries["user_role_bindings"] = "SELECT user_id,role_name,cluster,namespace FROM user_role_bindings"
	// Migration 029 replaces the table, including the text collation on
	// PostgreSQL. Give pgx a distinct statement key after that change.
	// Project every binding in both schemas so the fence stays identical.
	if migrated {
		queries["user_role_bindings"] += " AS access_bindings"
	}
	h := sha256.New()
	encoder := json.NewEncoder(h)
	if err := encoder.Encode(report); err != nil {
		return "", fmt.Errorf("encode fenced report: %w", err)
	}
	if err := encodePolicies(ctx, q, encoder, queries); err != nil {
		return "", fmt.Errorf("hash fenced policy: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func encodePolicies(ctx context.Context, q db.Reader, enc *json.Encoder, queries map[string]string) error {
	tables := make([]string, 0, len(queries))
	for table := range queries {
		tables = append(tables, table)
	}
	slices.Sort(tables)
	for _, table := range tables {
		rows, err := q.QueryContext(ctx, queries[table])
		if err != nil {
			return fmt.Errorf("query policy table %s: %w", table, err)
		}
		records, err := canonicalRows(rows)
		if err != nil {
			return fmt.Errorf("read policy table %s: %w", table, err)
		}
		// A table added during migration starts empty.
		if len(records) > 0 {
			if err := enc.Encode([]any{table, records}); err != nil {
				return fmt.Errorf("encode policy table %s: %w", table, err)
			}
		}
	}
	return nil
}
