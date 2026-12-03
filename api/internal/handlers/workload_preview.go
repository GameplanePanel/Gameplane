package handlers

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type scopeCoverage struct {
	Cluster     string   `json:"cluster"`
	Namespace   string   `json:"namespace"`
	Server      string   `json:"server"`
	UID         string   `json:"uid"`
	BeforeRoles []string `json:"beforeRoleIds"`
	AfterRoles  []string `json:"afterRoleIds"`
}

type scopeImpact struct {
	auditTargets []policyTarget
	Credentials  []credentialImpact `json:"credentials,omitempty"`
	Coverage     []scopeCoverage    `json:"coverage"`
	Targets      []policyTarget     `json:"targets"`
	Partial      bool               `json:"partial"`
	Future       bool               `json:"future"`
}

type scopeInventory struct {
	scope   scope.WorkloadIdentity
	servers []access.Server
	partial bool
}

// Standalone registries can use the panel database. Finish cluster reads before
// opening the policy transaction, then use these immutable target identities.
func inspectScope(ctx context.Context, target scope.WorkloadIdentity) scopeInventory {
	rt := access.RuntimeFrom(ctx)
	inventory := scopeInventory{scope: target}
	if rt == nil || rt.Registry == nil {
		inventory.partial = true
		return inventory
	}
	namespaces := []string{target.Namespace}
	if target.Namespace == "*" {
		namespaces = scope.AllowedNamespaces
	}
	for _, ns := range namespaces {
		live, err := rt.Registry.ResolveWorkloadScope(ctx, target.Cluster, ns)
		if err != nil || !target.Covers(live) {
			if target.Namespace != "*" || !apierrors.IsNotFound(err) {
				inventory.partial = true
			}
			continue
		}
		items, err := rt.Registry.ListServers(ctx, target.Cluster, ns)
		if err != nil {
			inventory.partial = true
			continue
		}
		for i := range items {
			// LIST enumerates UIDs. Project the freshly verified object: a
			// controller can update status between LIST and GET without changing
			// either the server identity or the effective assignment.
			server, err := rt.CurrentInventory(ctx, target.Cluster, ns, &items[i])
			if err != nil || server.Target.RegistrationUID != live.RegistrationUID || server.Target.NamespaceUID != live.NamespaceUID {
				inventory.partial = true
				continue
			}
			inventory.servers = append(inventory.servers, server)
		}
	}
	slices.SortFunc(inventory.servers, func(a, b access.Server) int { return strings.Compare(a.Target.UID, b.Target.UID) })
	return inventory
}

func matchingScopeRoles(role *workloadRole, target access.Target) ([]string, bool) {
	ids := []string{}
	unknown := false
	if role != nil {
		for _, r := range role.ServerRoles {
			switch {
			case r.Template == "" || (r.Template == target.Template && target.TemplateRoles[r.ID]):
				ids = append(ids, r.ID)
			case target.Template == "":
				unknown = true
			}
		}
	}
	return ids, unknown
}

type scopePreviewSubject struct {
	server   access.Server
	subject  int64
	before   access.Snapshot
	reviewer access.Snapshot
	visible  bool
}

// Resolve both sides of the proposed change under the same policy lock. A
// preview or stale confirmation rolls back the uncommitted replacement.
func applyScopePreview(ctx context.Context, tx *sql.Tx, actor scopeActor, inventory scopeInventory,
	beforeRole, afterRole *workloadRole, assignments []scopeAssignee, apply func(context.Context, *sql.Tx) error) (scopeImpact, error) {
	impact := scopeImpact{Coverage: []scopeCoverage{}, Targets: []policyTarget{}, Partial: inventory.partial, Future: true,
		Credentials: credentialEffects(inventory.scope, beforeRole, afterRole, false)}
	if !actor.user.IsPrimaryAdmin() && !actor.can(inventory.scope, "servers:inventory") && !actor.can(inventory.scope, "servers:read") {
		impact.Partial = true
	}
	var subjects []scopePreviewSubject
	for _, server := range inventory.servers {
		t := server.Target
		reviewer, err := access.LoadIn(ctx, tx, actor.user.ID, t)
		if err != nil {
			return impact, err
		}
		view := server.Request("server.view", sa.Selector{}, access.Projection("server.view"))
		visible := actor.user.IsPrimaryAdmin() || reviewer.Decide(view, server.Gates(ctx)).Status == access.Permitted
		if !visible {
			impact.Partial = true
		} else {
			beforeIDs, priorUnknown := matchingScopeRoles(beforeRole, t)
			afterIDs, nextUnknown := matchingScopeRoles(afterRole, t)
			impact.Partial = impact.Partial || priorUnknown || nextUnknown
			impact.Coverage = append(impact.Coverage, scopeCoverage{t.Cluster, t.Namespace, t.Name, t.UID, beforeIDs, afterIDs})
		}
		id := scope.WorkloadIdentity{Cluster: t.Cluster, RegistrationUID: t.RegistrationUID, Namespace: t.Namespace, NamespaceUID: t.NamespaceUID}
		seen := map[int64]bool{}
		for _, a := range assignments {
			if seen[a.UserID] || !a.Scope.Covers(id) {
				continue
			}
			seen[a.UserID] = true
			old, err := access.LoadIn(ctx, tx, a.UserID, t)
			if err != nil {
				return impact, err
			}
			subjects = append(subjects, scopePreviewSubject{server, a.UserID, old, reviewer, visible})
		}
	}
	if err := apply(ctx, tx); err != nil {
		return impact, err
	}
	for _, sub := range subjects {
		next, err := access.LoadIn(ctx, tx, sub.subject, sub.server.Target)
		if err != nil {
			return impact, err
		}
		target := policyDelta(ctx, sub.server, sub.subject, sub.before, next)
		if len(target.Decisions) > 0 {
			impact.auditTargets = append(impact.auditTargets, target)
		}
		if !sub.visible {
			continue
		}
		if !actor.user.IsPrimaryAdmin() {
			target.Decisions = access.DelegatePreview(sub.reviewer, target.Decisions)
		}
		if len(target.Decisions) > 0 {
			impact.Targets = append(impact.Targets, target)
		}
	}
	return impact, nil
}
