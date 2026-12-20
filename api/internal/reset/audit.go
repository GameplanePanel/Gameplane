package reset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// ValidateAuditHead requires an independently recorded, retained event for
// activation. Read-only inspection can still report a fresh or pruned table.
func (f Fence) ValidateAuditHead() error {
	if f.AuditID <= 0 || !validAuditHash(f.AuditHash) {
		return errors.New("activation requires a positive retained audit event ID and its SHA-256 hash")
	}
	return nil
}

func validAuditHash(hash string) bool {
	if len(hash) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func readAuditAnchor(ctx context.Context, q db.Reader, key string, target any) (bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT value FROM config WHERE key=?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", key, err)
	}
	if !strictjson.Decode([]byte(raw), target) {
		return false, fmt.Errorf("invalid %s", key)
	}
	return true, nil
}

// Audit writes the tail anchor atomically with the event. A matching backup
// and live report alone would also agree after a truncated audit tail.
func verifyAuditAnchor(ctx context.Context, q db.Reader, id int64, hash string) error {
	var head struct {
		LastID int64  `json:"lastID"`
		Hash   string `json:"hash"`
	}
	ok, err := readAuditAnchor(ctx, q, "audit.head", &head)
	if err != nil {
		return fmt.Errorf("check audit head: %w", err)
	}
	if !ok || id <= 0 || !validAuditHash(hash) || head.LastID != id || head.Hash != hash {
		return errors.New("audit event does not match the recorded audit head")
	}
	return nil
}

// Retention leaves both anchors when it removes the final event. Only a
// database without events or either anchor has the empty recovery position.
func recoveryAuditPosition(ctx context.Context, q db.Reader) (int64, string, error) {
	var id int64
	var hash string
	err := q.QueryRowContext(ctx, "SELECT id,COALESCE(hash,'') FROM audit_events ORDER BY id DESC LIMIT 1").Scan(&id, &hash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var prior struct {
			ID   int64  `json:"id"`
			Hash string `json:"hash"`
		}
		ok, err := readAuditAnchor(ctx, q, "audit.checkpoint", &prior)
		if err != nil {
			return 0, "", fmt.Errorf("check retained audit position: %w", err)
		}
		if !ok {
			var count int
			if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM config WHERE key='audit.head'").Scan(&count); err != nil {
				return 0, "", fmt.Errorf("inspect empty audit table: %w", err)
			}
			if count == 0 {
				return 0, "", nil
			}
			return 0, "", errors.New("audit events missing without a retention checkpoint")
		}
		id, hash = prior.ID, prior.Hash
	case err != nil:
		return 0, "", fmt.Errorf("read latest audit event: %w", err)
	}
	if err := verifyAuditAnchor(ctx, q, id, hash); err != nil {
		return 0, "", fmt.Errorf("verify recovery audit head: %w", err)
	}
	return id, hash, nil
}

func verifyRetainedAudit(ctx context.Context, tx *sql.Tx) error {
	result, err := audit.VerifySnapshot(ctx, tx)
	if err != nil {
		return fmt.Errorf("verify retained audit history: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("retained audit history failed verification at event %d", result.FirstBadID)
	}
	return nil
}

// The audit chain covers the event fields. A separate index determines
// which scope can read an event. Stream the index in primary key order,
// binding each assignment to the verified event without buffering history.
func encodeAuditScopes(ctx context.Context, tx *sql.Tx, enc *json.Encoder) error {
	rows, err := tx.QueryContext(ctx, `SELECT s.event_id,e.hash,s.registration_uid,s.namespace_uid,s.server_uid,s.operation,s.subject
		FROM audit_scope_targets s LEFT JOIN audit_events e ON e.id=s.event_id ORDER BY s.event_id`)
	if err != nil {
		return fmt.Errorf("read recovery audit scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var eventID int64
		var hash, registration, namespace, server, operation, subject string
		if err := rows.Scan(&eventID, &hash, &registration, &namespace, &server, &operation, &subject); err != nil {
			return fmt.Errorf("read scoped audit event: %w", err)
		}
		if !validAuditHash(hash) {
			return fmt.Errorf("missing verified event for audit scope %d", eventID)
		}
		if err := enc.Encode([]any{"audit_scope_targets", eventID, hash, registration, namespace, server, operation, subject}); err != nil {
			return fmt.Errorf("encode recovery audit scope: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate recovery audit scopes: %w", err)
	}
	return nil
}
