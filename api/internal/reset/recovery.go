package reset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

const checkpointVersion = 2

// RecoveryCheckpoint is retained independently of the SQL backup. The
// fingerprint covers current authorization state without disclosing secrets.
type RecoveryCheckpoint struct {
	Version   int    `json:"version"`
	Boundary  string `json:"boundary"`
	Policy    string `json:"policy"`
	AuditID   int64  `json:"auditId"`
	AuditHash string `json:"auditHash"`
}

// Verify requires the recovered decisions, owners, boundary and independent
// audit head to agree before the operator reopens ingress.
func (c RecoveryCheckpoint) Verify(expected RecoveryCheckpoint) error {
	if c.Version != checkpointVersion || expected.Version != checkpointVersion {
		return errors.New("unsupported recovery checkpoint version; retain a new checkpoint from the trusted live installation before recovery")
	}
	if c.Boundary == "" || len(c.Policy) != 64 || c != expected {
		return errors.New("recovered access or audit position differs from independently retained decisions; keep traffic fenced")
	}
	return nil
}

// Shared projections cover every stored input to server role, Block and
// template decisions. Credentials belong only in the recovery checkpoint.
func serverPolicyQueries() map[string]string {
	return map[string]string{
		"roles":                            "SELECT name,builtin FROM roles",
		"role_permissions":                 "SELECT role_name,permission FROM role_permissions",
		"user_role_bindings":               "SELECT user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid FROM user_role_bindings WHERE binding_kind<>'legacy'",
		"workload_permission_targets":      "SELECT role_name,permission,target_uid FROM workload_permission_targets",
		"server_access_roles":              "SELECT id,name,grants,retired,template_identity,revision,target_registration_uid,target_namespace_uid,target_server_uid FROM server_access_roles",
		"deleted_server_role_ids":          "SELECT id FROM deleted_server_role_ids",
		"workload_role_scopes":             "SELECT role_name,cluster,namespace,registration_uid,namespace_uid FROM workload_role_scopes",
		"workload_role_inheritance":        "SELECT role_name,server_role_id FROM workload_role_inheritance",
		"server_access_memberships":        "SELECT user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants FROM server_access_memberships",
		"server_access_member_roles":       "SELECT user_id,registration_uid,namespace_uid,server_uid,role_id FROM server_access_member_roles",
		"access_blocks":                    "SELECT id,subject_user,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors FROM access_blocks",
		"access_template_reviews":          "SELECT template_identity,policy FROM access_template_reviews",
		"access_template_permissions":      "SELECT template_identity,permission_id,definition,grant_json,approval_epoch FROM access_template_permissions",
		"access_template_contributions":    "SELECT template_identity,base_id,permission_id,source FROM access_template_contributions",
		"access_template_role_permissions": "SELECT role_id,template_identity,permission_id FROM access_template_role_permissions",
		"access_template_suspensions":      "SELECT registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch FROM access_template_suspensions",
		"access_template_observations":     "SELECT registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch,departure FROM access_template_observations",
	}
}

// AuthorizationVersion binds an impact preview to the policy read through
// q. Callers supply one stable snapshot or the locked management transaction.
// An active registration, namespace, server UID and template implementation
// are verified separately against the workload before taking the writer lock.
func AuthorizationVersion(ctx context.Context, q db.Reader) (string, error) {
	queries := serverPolicyQueries()
	queries["users"] = "SELECT id,username,role,role_source,suspended,session_epoch FROM users"
	queries["member_account_invitations"] = "SELECT user_id FROM member_account_invitations"
	queries["access_reset_state"] = "SELECT id,active,revision FROM access_reset_state"
	h := sha256.New()
	if err := encodePolicies(ctx, q, json.NewEncoder(h), queries); err != nil {
		return "", fmt.Errorf("hash authorization snapshot: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Checkpoint takes a repeatable read across policy tables. It ignores retired
// annotations, transient sessions, and personal data unrelated to authority.
func Checkpoint(ctx context.Context, store *db.Store, credential Credential, scopes []Scope) (RecoveryCheckpoint, error) {
	result := RecoveryCheckpoint{Version: checkpointVersion}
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
		return result, fmt.Errorf("verify recovery administrator: %w", err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT recovery_point FROM access_reset_state WHERE active=1 AND id=1").Scan(&result.Boundary); err != nil {
		return result, fmt.Errorf("read active recovery point: %w", err)
	}
	if result.Boundary == "" {
		result.Boundary = "fresh"
	}
	result.AuditID, result.AuditHash, err = recoveryAuditPosition(ctx, tx)
	if err != nil {
		return result, fmt.Errorf("read recovery audit position: %w", err)
	}
	if err := verifyRetainedAudit(ctx, tx); err != nil {
		return result, fmt.Errorf("check recovery audit evidence: %w", err)
	}
	h := sha256.New()
	encoder := json.NewEncoder(h)
	queries, err := legacyCredentialQueries(ctx, tx, false)
	if err != nil {
		return result, fmt.Errorf("inspect recovery credential tables: %w", err)
	}
	// Use named columns. Only authorization fields belong in a checkpoint.
	maps.Copy(queries, serverPolicyQueries())
	// Keep Secret ciphertext and its authenticated row version intact.
	// Registration health updates require a separate stable projection.
	queries["management_objects"] = managementObjects + " WHERE kind <> 'clusters'"
	queries["users"] = "SELECT id,username,display_name,role,role_source,suspended,pw_hash,session_epoch,sftp_username FROM users"
	queries["access_owner_transfer_journal"] = "SELECT operation_id,receipt,audit_event FROM access_owner_transfer_journal"
	queries["access_reset_review"] = "SELECT id,source,subject_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,prior_role,disposition,decided_by,decided_at,evidence,observed_at FROM access_reset_review"
	queries["access_reset_state"] = "SELECT revision FROM access_reset_state"
	queries["sftp_service_tokens"] = "SELECT id,cluster,digest,revoked_at,seeded,registration_uid FROM sftp_service_tokens"
	queries["sftp_cluster_endpoints"] = "SELECT cluster,address,host_key_fingerprint,registration_uid FROM sftp_cluster_endpoints"
	// Setup requires both addresses to agree. Other profile email changes
	// do not affect authorization.
	queries["member_account_invitations"] = `SELECT i.user_id,i.issuer_id,i.registration_uid,i.namespace_uid,i.server_uid,
		i.email,u.email,i.session_epoch,i.token_hash,i.expires_at,i.primary_role,i.targets,i.token_issuer_id
		FROM member_account_invitations i LEFT JOIN users u ON u.id=i.user_id`
	if err := encodePolicies(ctx, tx, encoder, queries); err != nil {
		return result, fmt.Errorf("hash recovery policy: %w", err)
	}
	if err := encodeRegistrations(ctx, tx, encoder); err != nil {
		return result, fmt.Errorf("hash standalone registrations: %w", err)
	}
	if err := encodeAuditScopes(ctx, tx, encoder); err != nil {
		return result, fmt.Errorf("hash recovery audit scopes: %w", err)
	}
	for _, s := range scopes {
		if err := encoder.Encode([]any{s.Cluster, s.Registration, s.Namespace, s.NamespaceUID, s.Unknown}); err != nil {
			return result, fmt.Errorf("encode recovery scope identity: %w", err)
		}
		for _, server := range s.Servers {
			if err := encoder.Encode([]string{server.Name, server.UID, server.Owner, server.HistoryDigest}); err != nil {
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
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recovery records: %w", err)
	}
	return records, nil
}
