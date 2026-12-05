package handlers

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type scopeCoverage struct {
	Cluster      string            `json:"cluster"`
	Namespace    string            `json:"namespace"`
	Server       string            `json:"server"`
	UID          string            `json:"uid"`
	BeforeRoles  []string          `json:"beforeRoleIds"`
	AfterRoles   []string          `json:"afterRoleIds"`
	Template     string            `json:"templateIdentity,omitempty"`
	Installation string            `json:"templateName,omitempty"`
	Visibility   []scopeVisibility `json:"visibility,omitempty"`
}

type scopeVisibility struct {
	UserID int64         `json:"userId"`
	Change access.Change `json:"change"`
}

type scopeImpact struct {
	auditTargets []policyTarget
	reviewed     []scopeReviewedServer
	Counts       scopeCounts        `json:"counts"`
	Credentials  []credentialImpact `json:"credentials,omitempty"`
	Coverage     []scopeCoverage    `json:"coverage"`
	Targets      []policyTarget     `json:"targets"`
	Partial      bool               `json:"partial"`
	Future       bool               `json:"future"`
}

type scopeInventory struct {
	scope      scope.WorkloadIdentity
	namespaces map[string]string
	servers    []access.Server
	partial    bool
}

// Standalone registries can use the panel database. Finish cluster reads before
// opening the policy transaction, then use these immutable target identities.
func inspectScope(ctx context.Context, target scope.WorkloadIdentity) scopeInventory {
	rt := access.RuntimeFrom(ctx)
	inventory := scopeInventory{scope: target, namespaces: map[string]string{}}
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
		inventory.namespaces[ns] = live.NamespaceUID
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
	beforeRole, afterRole *workloadRole, assignments []scopeAssignee, previewOnly bool, apply func(context.Context, *sql.Tx) error) (scopeImpact, error) {
	impact := scopeImpact{Coverage: []scopeCoverage{}, Targets: []policyTarget{}, Partial: inventory.partial, Future: true,
		Credentials: credentialEffects(inventory.scope, beforeRole, afterRole, false)}
	incomplete := inventory.partial || !actor.user.IsPrimaryAdmin() && !actor.can(inventory.scope, "servers:inventory") && !actor.can(inventory.scope, "servers:read")
	var subjects []scopePreviewSubject
	rowByUID := map[string]int{}
	for _, server := range inventory.servers {
		t := server.Target
		reviewer, err := access.LoadIn(ctx, tx, actor.user.ID, t)
		if err != nil {
			return impact, err
		}
		view := server.Request("server.view", sa.Selector{}, access.Projection("server.view"))
		visible := actor.user.IsPrimaryAdmin() || reviewer.Decide(view, server.Gates(ctx)).Status == access.Permitted
		if !visible {
			incomplete = true
		} else {
			beforeIDs, priorUnknown := matchingScopeRoles(beforeRole, t)
			afterIDs, nextUnknown := matchingScopeRoles(afterRole, t)
			impact.Partial = impact.Partial || priorUnknown || nextUnknown
			installation, _, _ := unstructured.NestedString(server.Object.Object, "spec", "templateRef", "name")
			rowByUID[t.UID] = len(impact.Coverage)
			impact.Coverage = append(impact.Coverage, scopeCoverage{Cluster: t.Cluster, Namespace: t.Namespace, Server: t.Name, UID: t.UID, BeforeRoles: beforeIDs, AfterRoles: afterIDs, Template: t.Template, Installation: installation})
		}
		impact.reviewed = append(impact.reviewed, scopeReviewedServer{Cluster: t.Cluster, Namespace: t.Namespace, Name: t.Name, UID: t.UID, RegistrationUID: t.RegistrationUID, NamespaceUID: t.NamespaceUID, Template: t.Template, Visible: visible})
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
	if previewOnly {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT workload_preview"); err != nil {
			return impact, err
		}
	}
	if err := apply(ctx, tx); err != nil {
		return impact, err
	}
	viewsPartial := incomplete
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
		viewReq := sub.server.Request("server.view", sa.Selector{}, access.Projection("server.view"))
		gates := sub.server.Gates(ctx)
		views := []access.Change{{Before: sub.before.Decide(viewReq, gates), After: next.Decide(viewReq, gates)}}
		if !actor.user.IsPrimaryAdmin() {
			target.Decisions = access.DelegatePreview(sub.reviewer, target.Decisions)
			views = access.DelegatePreview(sub.reviewer, views)
		}
		if len(views) > 0 {
			row := &impact.Coverage[rowByUID[sub.server.Target.UID]]
			row.Visibility = append(row.Visibility, scopeVisibility{UserID: sub.subject, Change: views[0]})
		} else {
			viewsPartial = true
		}
		if len(target.Decisions) > 0 {
			impact.Targets = append(impact.Targets, target)
		}
	}
	impact.Partial = impact.Partial || incomplete
	impact.Counts = summarizeScope(incomplete, impact.Coverage, beforeRole, afterRole)
	impact.Counts.NewlyVisible, impact.Counts.LosingVisibility = scopeVisibilityCounts(impact.Coverage, viewsPartial && len(assignments) > 0)
	if previewOnly {
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT workload_preview"); err != nil {
			return impact, err
		}
	}
	return impact, nil
}
