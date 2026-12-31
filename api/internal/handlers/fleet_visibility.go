package handlers

import (
	"context"
	"slices"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// All phases share the request deadline. Leave room for scope confirmation
// and the final SQL snapshot, so one slow registration cannot consume the
// entire budget and invalidate successful reads from every other site.
func newFleetWindow(parent context.Context) (context.Context, context.Context, context.Context, context.CancelFunc) {
	policy, stop := context.WithTimeout(parent, fleetTimeout)
	deadline, _ := policy.Deadline()
	reserve := min(time.Second, max(time.Duration(0), time.Until(deadline)/8))
	scan, stopScan := context.WithDeadline(policy, deadline.Add(-2*reserve))
	verify, stopVerify := context.WithDeadline(policy, deadline.Add(-reserve))
	return scan, verify, policy, func() {
		stopScan()
		stopVerify()
		stop()
	}
}

func (out *fleetResult[T]) currentFleetCollections(scan, verify, policy context.Context, reads []*collectionRead) map[*collectionRead]*auth.User {
	incomplete := scan.Err() != nil
	confirmed := make([]*collectionRead, len(reads))
	fleetParallel(len(reads), func(i int) {
		confirmed[i] = reads[i].confirm(verify)
	})
	incomplete = incomplete || verify.Err() != nil
	actors := confirmedPolicies(policy, confirmed)
	if incomplete || policy.Err() != nil {
		out.Partial = true
		out.Issues = append(out.Issues, *fleetSafeIssue("", "", "unavailable"))
	}
	return actors
}

// reportUnverified marks the result partial when a cluster the caller may read
// could not be verified. Its name stays out: the grant may belong to an earlier
// registration with the same name.
func (out *fleetResult[T]) reportUnverified() {
	out.Partial = true
	issue := *fleetSafeIssue("", "", "unavailable")
	if !slices.Contains(out.Issues, issue) {
		out.Issues = append(out.Issues, issue)
	}
}

// A guessed registration or namespace must not be distinguishable through
// the partial bit or a named issue when no reportable scope was verified.
func (out *fleetResult[T]) hideUnknown(f fleetFilter) {
	if (f.cluster != "" || f.namespace != "") && len(out.Items) == 0 && len(out.Scopes) == 0 {
		out.Partial = false
		out.Issues = []fleetIssue{}
	}
}

// Inventory alone covers visible server rows. An empty recovery collection
// requires both visibility of the workload and its own collection duty.
func fleetCollectionVisible(u *auth.User, kind, cl, ns string) bool {
	return u.Can(fleetReadPermission(kind), true, cl, ns) &&
		(kind == "servers" || u.Can("servers:read", true, cl, ns) || u.Can("servers:inventory", true, cl, ns))
}

func (r *fleetScopeResult) refresh(actor *auth.User, kind string) {
	if actor == nil {
		*r = fleetScopeResult{}
		return
	}
	id := r.read.id
	r.verified = fleetCollectionVisible(actor, kind, id.Cluster, id.Namespace)
	r.items = slices.DeleteFunc(r.items, func(row fleetResource) bool { return !r.read.visible(row.Target.UID) })
	if !r.verified && len(r.items) == 0 {
		*r = fleetScopeResult{}
		return
	}
	perms := fleetPermissions(actor, id.Cluster, id.Namespace)
	for i := range r.items {
		// Report missing evidence only for a row that survived the final policy check.
		if !r.partial && r.incomplete[r.items[i].Target.UID] {
			r.partial = true
			r.issue = fleetSafeIssue(id.Cluster, id.Namespace, "unavailable")
		}
		r.items[i].Permissions = perms
	}
}

func unfinishedPage(m metav1.ListInterface) bool {
	remaining := m.GetRemainingItemCount()
	return m.GetContinue() == "" && remaining != nil && *remaining != 0
}

func incompleteInventory(m metav1.ListInterface, n int, limit int64) bool {
	return m.GetContinue() != "" || unfinishedPage(m) || limit > 0 && int64(n) > limit
}
