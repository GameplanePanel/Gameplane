package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Tentative cluster, namespace and event discovery can skip servers with no
// possible grant. A nil map keeps every row. Candidates still require the
// normal live server and operation checks after this transaction closes.
func (rt Runtime) discoveryCandidates(ctx context.Context, actor int64, id scope.WorkloadIdentity, items []unstructured.Unstructured) (map[string]bool, error) {
	if len(items) == 0 {
		return map[string]bool{}, nil
	}
	tx, err := beginPolicyRead(ctx, rt.Store)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	candidates, err := discoveryCandidatesIn(ctx, tx, actor, id, items)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish discovery candidates: %w", err)
	}
	return candidates, nil
}

func discoveryCandidatesIn(ctx context.Context, q db.Reader, actor int64, id scope.WorkloadIdentity, items []unstructured.Unstructured) (map[string]bool, error) {
	if actor <= 0 {
		return map[string]bool{}, nil
	}
	p, err := readPolicyPrincipal(ctx, q, actor, false)
	if err != nil {
		return nil, err
	}
	if p.user.ID != actor {
		return map[string]bool{}, nil
	}
	if p.user.IsPrimaryAdmin() || len(p.user.Perms[id.Cluster]["*"]) != 0 {
		return nil, nil
	}
	for _, grant := range p.work {
		// An inherited or template role can apply even without fleet keys.
		if grant.Scope.Covers(id) {
			return nil, nil
		}
	}

	candidates := make(map[string]bool)
	// Some backends return more than the requested page limit.
	for batch := range slices.Chunk(items, policyBatchSize) {
		targets := make([]Target, 0, len(batch))
		for i := range batch {
			obj := &batch[i]
			if !discoveryServer(obj, id.Namespace) {
				continue
			}
			target := listedTarget(id, obj)
			if target.OwnerID == actor {
				candidates[target.UID] = true
				continue
			}
			targets = append(targets, target)
		}
		if len(targets) == 0 {
			continue
		}
		members, err := readMemberRows(ctx, q, actor, targets)
		if err != nil {
			return nil, err
		}
		for uid := range members {
			candidates[uid] = true
		}
	}
	return candidates, nil
}

func discoveryServer(obj *unstructured.Unstructured, namespace string) bool {
	ref := ListedServer(obj)
	return ref.namespace == namespace && ref.name != "" && ref.uid != ""
}
