package handlers

import (
	"context"
	"errors"
	"maps"
	"sync/atomic"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Authentication drops a stored grant whose cluster does not confirm its
// identity, so the caller's permissions no longer mention that cluster.
// missingGrants checks the stored grants again and reports whether the answer
// leaves out a scope they cover. The result may only set the anonymous partial
// warning: it authorizes no row and must never name the scope.
//
// The lookups run beside the scan. Call the returned function to wait for them.
func (h fleetHandler) missingGrants(ctx context.Context, u *auth.User, clusters []fleetCluster, namespaces []string, visible func(u *auth.User, cl, ns string) bool) func() bool {
	if u.IsPrimaryAdmin() {
		return func() bool { return false }
	}
	done := make(chan bool, 1)
	go func() { done <- h.findMissingGrants(ctx, u, clusters, namespaces, visible) }()
	return func() bool { return <-done }
}

func (h fleetHandler) findMissingGrants(ctx context.Context, u *auth.User, clusters []fleetCluster, namespaces []string, visible func(u *auth.User, cl, ns string) bool) bool {
	grants, err := auth.ReadWorkloadGrants(ctx, h.store.DB, u.ID)
	if err != nil {
		return true
	}
	type candidate struct{ cluster, namespace string }
	var candidates []candidate
	for _, c := range clusters {
		stored := withStoredGrants(u, grants, func(id scope.WorkloadIdentity) bool {
			return id.Cluster == c.id && (c.registration == "" || id.RegistrationUID == c.registration)
		})
		for _, ns := range namespaces {
			if !visible(stored, c.id, ns) || visible(u, c.id, ns) {
				continue
			}
			// Beyond the limit nothing more is looked up, so coverage is unknown.
			if len(candidates) == fleetMaxScopes {
				return true
			}
			candidates = append(candidates, candidate{c.id, ns})
		}
	}
	var missing atomic.Bool
	fleetParallel(len(candidates), func(i int) {
		c := candidates[i]
		ctx, cancel := context.WithTimeout(ctx, fleetScopeTimeout)
		defer cancel()
		live, err := h.reg.ResolveWorkloadScope(ctx, c.cluster, c.namespace)
		if err != nil {
			if !errors.Is(err, kube.ErrWorkloadNamespaceAbsent) {
				missing.Store(true)
			}
			return
		}
		// The cluster answers now. A grant for this same generation was still
		// left out of this request. One for an earlier generation is void.
		if visible(withStoredGrants(u, grants, func(id scope.WorkloadIdentity) bool { return id.Covers(live) }), c.cluster, c.namespace) {
			missing.Store(true)
		}
	})
	return missing.Load()
}

// withStoredGrants copies the caller and adds the stored grants that match,
// without verifying them. Never use the result to authorize anything.
func withStoredGrants(u *auth.User, grants []auth.WorkloadGrants, match func(scope.WorkloadIdentity) bool) *auth.User {
	perms := make(map[string]map[string]map[string]struct{}, len(u.Perms))
	for cl, namespaces := range u.Perms {
		perms[cl] = make(map[string]map[string]struct{}, len(namespaces))
		for ns, keys := range namespaces {
			perms[cl][ns] = maps.Clone(keys)
		}
	}
	matched := map[scope.WorkloadIdentity]bool{}
	for _, grant := range grants {
		matched[grant.Scope] = match(grant.Scope)
	}
	auth.AddWorkloadPerms(perms, grants, matched, rbac.WorkloadPermissionAllowed)
	return &auth.User{ID: u.ID, Perms: perms}
}

// confirmedGone tells a removed namespace or registration from a cluster that
// did not answer. A 404 that doesn't name the registration can come from a
// gateway in front of the cluster, so it proves nothing.
func confirmedGone(err error, cluster string) bool {
	if errors.Is(err, kube.ErrWorkloadNamespaceAbsent) || errors.Is(err, scope.ErrForbiddenCluster) {
		return true
	}
	var status apierrors.APIStatus
	if !apierrors.IsNotFound(err) || !errors.As(err, &status) {
		return false
	}
	details := status.Status().Details
	return details != nil && details.Group == kube.GVRCluster.Group && details.Kind == kube.GVRCluster.Resource && details.Name == cluster
}

// lost reports a scope that was verified first but could not be confirmed
// again after its rows were read, so they were dropped.
func (c *collectionRead) lost() bool {
	return c != nil && c.unconfirmed
}
