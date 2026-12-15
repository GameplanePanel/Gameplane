package handlers

import (
	"context"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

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

func (r *fleetScopeResult) refresh(ctx context.Context, kind string) {
	actor, ok := r.read.current(ctx)
	if !ok {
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
