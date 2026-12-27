package access

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// ReviewInventory covers the verified inputs to Server.Request and Server.Gates.
// An unrelated controller status update must not invalidate a confirmation.
// Return only a digest, never the potentially sensitive runtime configuration.
func ReviewInventory(servers []Server) (string, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, s := range servers {
		if s.Object == nil {
			return "", db.ErrAccessConflict
		}
		if err := enc.Encode([]any{s.Target, s.Candidate, s.Object.Object["spec"], s.templateSpec, s.image, s.dataRoot}); err != nil {
			return "", fmt.Errorf("hash reviewed server: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ScopePreview keeps prospective permission snapshots private. In particular,
// a dormant account's grants may explain a proposed change but must never
// supply authority for a real request.
type ScopePreview struct {
	before Snapshot
}

// BeginScopePreview captures the state before a provisional assignment or
// role change. Compare it within the same management transaction.
func BeginScopePreview(ctx context.Context, q db.Reader, userID int64, t Target) (ScopePreview, error) {
	before, err := loadPolicy(ctx, q, userID, t, policyChange{previewReactivation: true})
	if err != nil {
		return ScopePreview{}, fmt.Errorf("preview current workload access: %w", err)
	}
	return ScopePreview{before: before}, nil
}

// Changes evaluates the proposed state for the same principal and target.
func (p ScopePreview) Changes(ctx context.Context, q db.Reader, gates Gates) ([]Change, error) {
	after, err := loadPolicy(ctx, q, p.before.UserID, p.before.Target, policyChange{previewReactivation: true})
	if err != nil {
		return nil, fmt.Errorf("preview proposed workload access: %w", err)
	}
	return Preview(p.before, after, PreviewRequests(p.before, after, gates), gates), nil
}

// PreviewRoleImpact includes suspended and pending assignees. Return only
// coverage and changes so the simulated grants cannot authorize a request.
func PreviewRoleImpact(ctx context.Context, q db.Reader, userID int64, t Target, prior string, next *db.LiveServerRole, gates Gates) (bool, []Change, error) {
	change := policyChange{previewReactivation: true}
	before, err := loadPolicy(ctx, q, userID, t, change)
	if err != nil {
		return false, nil, fmt.Errorf("preview current server role: %w", err)
	}
	if !before.HasServerRole(prior) {
		return false, nil, nil
	}
	change.role = next
	after, err := loadPolicy(ctx, q, userID, t, change)
	if err != nil {
		return false, nil, fmt.Errorf("preview proposed server role: %w", err)
	}
	return true, Preview(before, after, PreviewRequests(before, after, gates), gates), nil
}

// PreviewBlockImpact evaluates both sides of a Block with reactivation
// enabled for this comparison only.
func PreviewBlockImpact(ctx context.Context, q db.Reader, userID int64, t Target, id string, next *BlockRule, gates Gates) ([]Change, error) {
	before, err := loadPolicy(ctx, q, userID, t, policyChange{previewReactivation: true})
	if err != nil {
		return nil, fmt.Errorf("preview current Block: %w", err)
	}
	after := before.WithBlock(id, next)
	requests := PreviewRequests(before, after, gates)
	for _, snapshot := range []Snapshot{before, after} {
		for _, b := range snapshot.blocks {
			if b.id != id {
				continue
			}
			for _, sel := range blockReviewSelectors(b, gates.server) {
				r := Request{Action: b.action, Selector: sel, Operation: Projection(b.action)}
				if gates.server != nil {
					// Dispatch qualifies the current selector even if an installed
					// module has changed since the Block was placed.
					r = gates.server.Request(b.action, sel, r.Operation)
				}
				if sel.Mode == "subtree" {
					r.Selector.Mode = "exact"
				}
				if !slices.Contains(requests, r) {
					requests = append(requests, r)
				}
			}
		}
	}
	return Preview(before, after, requests, gates), nil
}

// A selector-wide Block can affect a fleet or owner grant even when the
// account has no explicit role selectors to enumerate in PreviewRequests.
func blockReviewSelectors(b block, server *Server) []sa.Selector {
	if len(b.selectors) != 0 || server == nil {
		return b.selectors
	}
	a, _ := sa.Lookup(b.action)
	var out []sa.Selector
	switch a.SelectorKind {
	case sa.PathSelector:
		out = append(out, sa.Selector{Path: ".", Mode: "exact"})
	case sa.FieldSelector:
		fields := server.SettingsFields(b.action)
		if b.action == "metrics.view" {
			fields = server.MetricIDs()
		}
		for _, field := range fields {
			out = append(out, sa.Selector{Field: field})
		}
	case sa.ActionSelector:
		for _, id := range server.CommandIDs() {
			out = append(out, sa.Selector{ActionID: id})
		}
	}
	return out
}
