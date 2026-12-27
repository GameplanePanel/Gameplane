package handlers

import (
	"context"
	"database/sql"
	"fmt"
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
	subjects     map[int64]scopeSubjectState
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
	before   access.ScopePreview
	reviewer access.Snapshot
	visible  bool
}

// Include the subject in the receipt even if the inventory is unavailable
// or there are no servers yet. These inputs stay private to the digest.
type scopeSubjectState struct {
	Role, Source                            string
	PrimaryBinding, Suspended, PendingSetup bool
}

func scopeSubjectStates(ctx context.Context, tx *sql.Tx, assignments []scopeAssignee) (map[int64]scopeSubjectState, error) {
	out := make(map[int64]scopeSubjectState)
	for _, a := range assignments {
		if _, found := out[a.UserID]; found {
			continue
		}
		var state scopeSubjectState
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(u.role,''), u.role_source, u.suspended<>0,
			EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id),
			EXISTS(SELECT 1 FROM user_role_bindings b WHERE b.user_id=u.id AND b.role_name=u.role
				AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*')
			FROM users u WHERE u.id=?`, a.UserID).Scan(&state.Role, &state.Source, &state.Suspended, &state.PendingSetup, &state.PrimaryBinding)
		if err != nil {
			return nil, fmt.Errorf("read workload review subject: %w", err)
		}
		out[a.UserID] = state
	}
	return out, nil
}

// Resolve both sides of the proposed change under the same policy lock. A
// preview or stale confirmation rolls back the uncommitted replacement.
func applyScopePreview(ctx context.Context, tx *sql.Tx, actor scopeActor, inventory scopeInventory,
	beforeRole, afterRole *workloadRole, assignments []scopeAssignee, previewOnly bool, apply func(context.Context, *sql.Tx) error) (scopeImpact, error) {
	impact := scopeImpact{Coverage: []scopeCoverage{}, Targets: []policyTarget{}, Partial: inventory.partial, Future: true,
		Credentials: credentialEffects(inventory.scope, beforeRole, afterRole, false)}
	states, err := scopeSubjectStates(ctx, tx, assignments)
	if err != nil {
		return impact, err
	}
	impact.subjects = states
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
			old, err := access.BeginScopePreview(ctx, tx, a.UserID, t)
			if err != nil {
				return impact, err
			}
			subjects = append(subjects, scopePreviewSubject{server, a.UserID, old, reviewer, visible})
		}
	}
	if previewOnly {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT workload_preview"); err != nil {
			return impact, fmt.Errorf("start provisional workload change: %w", err)
		}
	}
	if err := apply(ctx, tx); err != nil {
		return impact, err
	}
	viewsPartial := incomplete
	for _, sub := range subjects {
		gates := sub.server.Gates(ctx)
		changes, err := sub.before.Changes(ctx, tx, gates)
		if err != nil {
			return impact, err
		}
		var views []access.Change
		for _, change := range changes {
			if change.After.Request.Action == "server.view" {
				views = append(views, change)
				break
			}
		}
		state := states[sub.subject]
		target := changedDecisions(sub.server, sub.subject, changes)
		target.Suspended, target.PendingSetup = state.Suspended, state.PendingSetup
		if len(target.Decisions) > 0 {
			impact.auditTargets = append(impact.auditTargets, target)
		}
		if !sub.visible {
			continue
		}
		if state.Suspended || state.PendingSetup {
			// A future reactivation can expose permissions, but does not
			// change current visibility or disclose status to delegates.
			if actor.user.IsPrimaryAdmin() && len(target.Decisions) > 0 {
				impact.Targets = append(impact.Targets, target)
			}
			continue
		}
		if !actor.user.IsPrimaryAdmin() {
			target.Decisions = access.DelegatePreview(sub.reviewer, target.Decisions, gates)
			views = access.DelegatePreview(sub.reviewer, views, gates)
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
			return impact, fmt.Errorf("undo provisional workload change: %w", err)
		}
	}
	return impact, nil
}
