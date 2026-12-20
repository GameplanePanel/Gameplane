package reset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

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
