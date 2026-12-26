package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type scopeReviewedServer struct {
	Cluster, Namespace, Name, UID, RegistrationUID, NamespaceUID, Template string
	Visible                                                                bool
}

type scopeReceipt struct {
	Partial    bool              `json:"partial"`
	Namespaces map[string]string `json:"namespaces"`
	Servers    map[string]string `json:"servers"`
}

func reviewedScope(inventory scopeInventory, impact scopeImpact) (scopeReceipt, error) {
	r := scopeReceipt{Partial: inventory.partial, Namespaces: inventory.namespaces, Servers: map[string]string{}}
	byUID := map[string][]policyTarget{}
	for _, t := range impact.auditTargets {
		byUID[t.UID] = append(byUID[t.UID], t)
	}
	visible := map[string]scopeCoverage{}
	for _, c := range impact.Coverage {
		visible[c.UID] = c
	}
	for _, s := range impact.reviewed {
		digest, err := policyDigest([]any{s, visible[s.UID], byUID[s.UID]})
		if err != nil {
			return r, err
		}
		r.Servers[s.Cluster+"/"+s.Namespace+"/"+s.Name] = digest
	}
	return r, nil
}

// Confirm every previously reviewed name that still exists. A new server
// inherits according to the reviewed rule. A name that now denotes a new UID
// or whose effective decision changed requires another review.
func (current scopeReceipt) covers(previous scopeReceipt) bool {
	if previous.Partial != current.Partial {
		return false
	}
	for name, old := range previous.Namespaces {
		live, found := current.Namespaces[name]
		if found && live != old || !found && current.Partial {
			return false
		}
	}
	for name, old := range previous.Servers {
		live, found := current.Servers[name]
		if found && live != old || !found && current.Partial {
			return false
		}
	}
	return true
}

func scopeReview(ctx context.Context, tx *sql.Tx, actor int64, proposal any, inventory scopeInventory, impact scopeImpact, previewOnly bool, presented string) (string, error) {
	r, err := reviewedScope(inventory, impact)
	if err != nil {
		return "", err
	}
	base, err := policyDigest([]any{proposal, impact.subjects})
	if err != nil {
		return "", err
	}
	if !previewOnly {
		return consumeReview(ctx, tx, actor, base, presented, r)
	}
	token, err := policyDigest([]any{actor, base, r})
	if err != nil {
		return "", err
	}
	return saveReview(ctx, tx, actor, base, token, r)
}

// consumeReview runs inside the user's change transaction. Failed writes
// roll back consumption. The database lock serializes concurrent confirmations.
func consumeReview(ctx context.Context, tx *sql.Tx, actor int64, base, presented string, r scopeReceipt) (string, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT reviewed FROM workload_preview_receipts WHERE token=? AND actor_id=? AND proposal=? AND expires_at>?`, presented, actor, base, time.Now().Unix()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errScopeChanged
	}
	if err != nil {
		return "", fmt.Errorf("read scope preview receipt: %w", err)
	}
	var previous scopeReceipt
	if err = json.Unmarshal([]byte(raw), &previous); err != nil {
		return "", fmt.Errorf("decode scope preview receipt: %w", err)
	}
	if !r.covers(previous) {
		return "", errScopeChanged
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM workload_preview_receipts WHERE token=?", presented); err != nil {
		return "", fmt.Errorf("consume scope preview receipt: %w", err)
	}
	return presented, nil
}

// saveReview commits the receipt only. Callers may not leave proposed
// changes in the transaction used to record a review.
func saveReview(ctx context.Context, tx *sql.Tx, actor int64, base, token string, r scopeReceipt) (string, error) {
	now := time.Now()
	raw, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("encode scope preview receipt: %w", err)
	}
	expires := now.Add(15 * time.Minute).Unix()
	if _, err = tx.ExecContext(ctx, "DELETE FROM workload_preview_receipts WHERE expires_at<=?", now.Unix()); err != nil {
		return "", fmt.Errorf("expire scope preview receipts: %w", err)
	}
	// Keep the most recent reviews, bounding storage both per account and for
	// the panel. Exclude this token when finding slots for its refresh.
	if _, err = tx.ExecContext(ctx, `DELETE FROM workload_preview_receipts WHERE actor_id=? AND token<>? AND token NOT IN (SELECT token FROM workload_preview_receipts WHERE actor_id=? AND token<>? ORDER BY expires_at DESC,token LIMIT 31)`, actor, token, actor, token); err != nil {
		return "", fmt.Errorf("prune actor's scope preview receipts: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM workload_preview_receipts WHERE token<>? AND token NOT IN (SELECT token FROM workload_preview_receipts WHERE token<>? ORDER BY expires_at DESC,token LIMIT 2047)`, token, token); err != nil {
		return "", fmt.Errorf("prune scope preview receipts: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO workload_preview_receipts(token,actor_id,proposal,reviewed,expires_at) VALUES(?,?,?,?,?) ON CONFLICT(token) DO UPDATE SET expires_at=excluded.expires_at`, token, actor, base, string(raw), expires); err != nil {
		return "", fmt.Errorf("store scope preview receipt: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return "", fmt.Errorf("commit scope preview receipt: %w", err)
	}
	return token, nil
}
