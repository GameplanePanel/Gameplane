package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

type retentionPrefix struct {
	boundary       chainCheckpoint
	count, pending int64
}

// A checkpoint can only replace a prefix of the chain. Rows may arrive out
// of timestamp order (including across API replicas), so stop at the first
// retained row. Verify each expiring hash before allowing it to be forgotten.
func expiredPrefix(ctx context.Context, tx *sql.Tx, cutoff time.Time, delivered int64, keep bool) (retentionPrefix, error) {
	var prefix retentionPrefix
	var prior chainCheckpoint
	raw, ok, err := db.ConfigValueTx(ctx, tx, chainConfigKey)
	if err != nil {
		return prefix, fmt.Errorf("read retention checkpoint: %w", err)
	}
	if ok {
		if err := json.Unmarshal([]byte(raw), &prior); err != nil {
			return prefix, fmt.Errorf("decode retention checkpoint: %w", err)
		}
		if prior.ID <= 0 || prior.Hash == "" {
			return prefix, errors.New("invalid audit retention checkpoint")
		}
	}
	checkpoint := prior.ID
	for {
		more, err := prefix.scanBatch(ctx, tx, cutoff, delivered, keep, &prior)
		if err != nil {
			return prefix, err
		}
		if !more {
			break
		}
	}
	if prefix.count > 0 {
		// A cleared first hash can look like a legacy event. Confirm that
		// the surviving chain really starts at the proposed checkpoint,
		// including at genesis when only pre-chain rows are being pruned.
		var previous string
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(prev_hash,'') FROM audit_events
			WHERE id>? AND hash IS NOT NULL AND hash<>'' ORDER BY id LIMIT 1`, prefix.boundary.ID).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return prefix, fmt.Errorf("read audit retention successor: %w", err)
		}
		if err == nil && previous != prefix.boundary.Hash {
			return prefix, errors.New("retained audit chain disagrees with retention boundary")
		}
		broken, err := verifyHead(ctx, tx, checkpoint, 0)
		if err != nil {
			return prefix, fmt.Errorf("verify retention head: %w", err)
		}
		if broken != nil {
			return prefix, errors.New("unverified audit retention head")
		}
	}
	return prefix, nil
}

// Limit the query itself. Closing a partially read PostgreSQL cursor can
// otherwise drain the entire retained history while the chain is locked.
const retentionBatch = 128

func (prefix *retentionPrefix) scanBatch(ctx context.Context, tx *sql.Tx, cutoff time.Time, delivered int64, keep bool, prior *chainCheckpoint) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,ts,actor,method,path,COALESCE(target,''),status,
		COALESCE(ip,''),COALESCE(reason,''),COALESCE(source,''),COALESCE(prev_hash,''),COALESCE(hash,'')
		FROM audit_events WHERE id > ? ORDER BY id LIMIT ?`, prior.ID, retentionBatch)
	if err != nil {
		return false, fmt.Errorf("read audit retention candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var event Event
		var previous, hash string
		if err := rows.Scan(&event.ID, &event.TS, &event.Actor, &event.Method, &event.Path, &event.Target, &event.Status,
			&event.IP, &event.Reason, &event.Source, &previous, &hash); err != nil {
			return false, fmt.Errorf("scan audit retention candidate: %w", err)
		}
		stamp, known := storedTimestamp(event.TS)
		if !known || !stamp.Before(cutoff) {
			break
		}
		// Rows from before migration 005 have neither hash and can only
		// precede the first hashed event. A later gap invalidates retention.
		if event.ID <= prior.ID || previous != prior.Hash ||
			hash == "" && previous != "" || hash != "" && hash != computeHash(previous, event) {
			return false, fmt.Errorf("unverified audit retention candidate %d", event.ID)
		}
		count++
		*prior = chainCheckpoint{ID: event.ID, Hash: hash}
		if event.ID > delivered {
			prefix.pending++
			if keep {
				continue
			}
		}
		prefix.count++
		prefix.boundary = *prior
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate audit retention candidates: %w", err)
	}
	if err := rows.Close(); err != nil {
		return false, fmt.Errorf("close audit retention candidates: %w", err)
	}
	return count == retentionBatch, nil
}

// purgeExpired holds the same chain lock as appendEvent. Determine retained
// webhook rows and deleted rows from a single cursor and event ordering.
func (a *Auditor) purgeExpired(ctx context.Context, tx *sql.Tx, cutoff time.Time, keep bool) (retentionPrefix, error) {
	delivered := int64(math.MaxInt64)
	if a.webhook.durable() {
		var err error
		delivered, err = webhookDeliveredID(ctx, tx)
		if err != nil {
			return retentionPrefix{}, fmt.Errorf("read retention delivery position: %w", err)
		}
	}
	prefix, err := expiredPrefix(ctx, tx, cutoff, delivered, keep)
	if err != nil || prefix.count == 0 {
		return prefix, err
	}
	boundary := prefix.boundary
	if boundary.Hash != "" {
		raw, err := json.Marshal(boundary)
		if err != nil {
			return prefix, fmt.Errorf("encode audit checkpoint: %w", err)
		}
		if err := writeConfigTx(ctx, tx, chainConfigKey, string(raw)); err != nil {
			return prefix, fmt.Errorf("write audit checkpoint: %w", err)
		}
	}

	// The scope index began in migration 032. SQLite connections can have
	// foreign keys disabled, so explicitly remove exactly the linked rows.
	indexQuery := "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='audit_scope_targets')"
	if a.db.Driver == "postgres" {
		indexQuery = "SELECT to_regclass('audit_scope_targets') IS NOT NULL"
	}
	var indexed bool
	if err := tx.QueryRowContext(ctx, indexQuery).Scan(&indexed); err != nil {
		return prefix, fmt.Errorf("check audit scope index: %w", err)
	}
	if indexed {
		if _, err := tx.ExecContext(ctx, `DELETE FROM audit_scope_targets WHERE event_id IN
			(SELECT id FROM audit_events WHERE id<=?)`, boundary.ID); err != nil {
			return prefix, fmt.Errorf("prune audit scope index: %w", err)
		}
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM audit_events WHERE id<=?", boundary.ID)
	if err != nil {
		return prefix, fmt.Errorf("prune audit events: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return prefix, fmt.Errorf("count pruned audit events: %w", err)
	}
	if n != prefix.count {
		return prefix, errors.New("audit retention prefix changed")
	}
	return prefix, nil
}
