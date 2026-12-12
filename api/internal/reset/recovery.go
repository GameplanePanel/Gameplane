package reset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// RecoveryCheckpoint is retained independently of the SQL backup. The
// fingerprint covers current authorization state without disclosing secrets.
type RecoveryCheckpoint struct {
	Boundary  string `json:"boundary"`
	Policy    string `json:"policy"`
	AuditID   int64  `json:"auditId"`
	AuditHash string `json:"auditHash"`
}

// Verify requires the recovered decisions, owners, boundary and independent
// audit head to agree before the operator reopens ingress.
func (c RecoveryCheckpoint) Verify(expected RecoveryCheckpoint) error {
	if c.Boundary == "" || len(c.Policy) != 64 || c != expected {
		return errors.New("recovered access or audit position differs from independently retained decisions; keep traffic fenced")
	}
	return nil
}

// Checkpoint takes a repeatable read across policy tables. It ignores retired
// annotations, transient sessions, and personal data unrelated to authority.
func Checkpoint(ctx context.Context, store *db.Store, credential Credential, scopes []Scope) (RecoveryCheckpoint, error) {
	var result RecoveryCheckpoint
	opts := &sql.TxOptions{ReadOnly: true}
	if store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := store.DB.BeginTx(ctx, opts)
	if err != nil {
		return result, fmt.Errorf("begin recovery checkpoint: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := credential.Admin(ctx, tx, true); err != nil {
		return result, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT recovery_point FROM access_reset_state WHERE active=1 AND id=1").Scan(&result.Boundary); err != nil {
		return result, fmt.Errorf("read active recovery point: %w", err)
	}
	if result.Boundary == "" {
		result.Boundary = "fresh"
	}
	err = tx.QueryRowContext(ctx, "SELECT id,COALESCE(hash,'') FROM audit_events ORDER BY id DESC LIMIT 1").Scan(&result.AuditID, &result.AuditHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, fmt.Errorf("read recovery audit position: %w", err)
	}
	h := sha256.New()
	encoder := json.NewEncoder(h)
	queries := []string{
		"SELECT id,role,role_source,suspended FROM users",
		"SELECT name,builtin FROM roles",
		"SELECT * FROM role_permissions",
		"SELECT * FROM user_role_bindings WHERE binding_kind<>'legacy'",
		"SELECT * FROM workload_permission_targets",
		"SELECT * FROM server_access_roles",
		"SELECT * FROM deleted_server_role_ids",
		"SELECT * FROM workload_role_scopes",
		"SELECT * FROM workload_role_inheritance",
		"SELECT * FROM server_access_memberships",
		"SELECT * FROM server_access_member_roles",
		"SELECT * FROM access_blocks",
		"SELECT * FROM access_template_reviews",
		"SELECT * FROM access_template_permissions",
		"SELECT * FROM access_template_contributions",
		"SELECT * FROM access_template_role_permissions",
		"SELECT * FROM access_template_suspensions",
		"SELECT * FROM access_template_observations",
		"SELECT * FROM access_owner_transfer_journal",
		"SELECT * FROM access_reset_review",
		"SELECT revision FROM access_reset_state",
	}
	for _, query := range queries {
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return result, fmt.Errorf("query recovery policy (%s): %w", query, err)
		}
		records, err := canonicalRows(rows)
		if err != nil {
			return result, fmt.Errorf("read recovery policy (%s): %w", query, err)
		}
		if err := encoder.Encode([]any{query, records}); err != nil {
			return result, fmt.Errorf("encode recovery policy records: %w", err)
		}
	}
	for _, s := range scopes {
		if err := encoder.Encode([]any{s.Cluster, s.Registration, s.Namespace, s.NamespaceUID, s.Unknown}); err != nil {
			return result, fmt.Errorf("encode recovery scope identity: %w", err)
		}
		for _, server := range s.Servers {
			if err := encoder.Encode([]string{server.UID, server.Owner, server.HistoryDigest}); err != nil {
				return result, fmt.Errorf("encode recovery server identity: %w", err)
			}
		}
	}
	result.Policy = hex.EncodeToString(h.Sum(nil))
	return result, nil
}

func canonicalRows(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("read recovery record columns: %w", err)
	}
	var records []string
	values := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range ptrs {
		ptrs[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("scan recovery record: %w", err)
		}
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				values[i] = string(b)
			}
		}
		raw, err := json.Marshal(values)
		if err != nil {
			return nil, fmt.Errorf("encode recovery record: %w", err)
		}
		records = append(records, string(raw))
	}
	slices.Sort(records)
	return records, rows.Err()
}
