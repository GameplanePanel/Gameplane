package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// These capabilities describe the read response only. They must not be
// copied into a proposed change or used instead of live mutation guards.
type scopeRoleProjection struct {
	workloadRole
	Assignable bool `json:"assignable"`
	Editable   bool `json:"editable"`
	Deletable  bool `json:"deletable"`
}

type bindingCapabilities struct {
	Revocable  bool `json:"revocable"`
	Rebindable bool `json:"rebindable"`
}

// Verify each distinct scope before opening the SQL snapshot. A missing
// registration or unreachable namespace cannot establish a replacement.
func bindingTargets(ctx context.Context, resolver scope.WorkloadResolver, bindings []scopeBindingRow) map[scope.WorkloadIdentity]scope.WorkloadIdentity {
	out := make(map[scope.WorkloadIdentity]scope.WorkloadIdentity)
	if resolver == nil {
		return out
	}
	seen := make(map[[2]string]scope.WorkloadIdentity)
	for _, binding := range bindings {
		key := [2]string{binding.Cluster, binding.Namespace}
		current, found := seen[key]
		if !found {
			scopeID, err := resolver.ResolveWorkloadScope(ctx, binding.Cluster, binding.Namespace)
			if err == nil && scopeID.Verified() && scopeID.Cluster == binding.Cluster && scopeID.Namespace == binding.Namespace {
				current = scopeID
			}
			seen[key] = current
		}
		out[binding.identity()] = current
	}
	return out
}

func (a scopeActor) bindingActions(ctx context.Context, tx *sql.Tx, subject int64, b bindingDTO, live scope.WorkloadIdentity) (bindingCapabilities, error) {
	old := b.identity()
	if !live.Verified() || !old.Verified() || !a.mayBind(live, "bindings:revoke") {
		return bindingCapabilities{}, nil
	}
	if err := a.checkRecipient(ctx, tx, subject, live); err != nil {
		if errors.Is(err, errScopeDenied) || errors.Is(err, db.ErrPendingAccessReview) {
			return bindingCapabilities{}, nil
		}
		return bindingCapabilities{}, fmt.Errorf("check binding recipient: %w", err)
	}
	r, err := readWorkloadRole(ctx, tx, b.RoleName)
	if errors.Is(err, errScopeRoleMissing) {
		return bindingCapabilities{}, nil
	}
	if err != nil {
		return bindingCapabilities{}, fmt.Errorf("check binding role: %w", err)
	}
	ok, err := a.canConvey(ctx, tx, old, r)
	if err != nil || !ok {
		return bindingCapabilities{}, err
	}
	return bindingCapabilities{
		Revocable:  live == old,
		Rebindable: live != old && a.user.IsPrimaryAdmin() && a.mayBind(live, "bindings:assign"),
	}, nil
}

func (h *userHandler) scopeRoleProjections(ctx context.Context, id scope.WorkloadIdentity) ([]scopeRoleProjection, error) {
	caller := auth.UserFromContext(ctx)
	verified, err := h.verifyCaller(ctx, caller.ID)
	if err != nil {
		return nil, fmt.Errorf("verify scope role reviewer: %w", err)
	}
	checked := map[scope.WorkloadIdentity]bool{id: true}
	if id.Namespace == "*" && caller.Can("scopeRoles:edit", true, id.Cluster, "*") && caller.Can("bindings:read", true, id.Cluster, "*") {
		resolver, _ := h.clusters.(scope.WorkloadResolver)
		if resolver != nil {
			for _, ns := range scope.AllowedNamespaces {
				live, err := resolver.ResolveWorkloadScope(ctx, id.Cluster, ns)
				if err == nil && live.Namespace == ns && id.Covers(live) {
					checked[live] = true
				}
			}
		}
	}
	tx, err := h.db.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin scope role listing: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, caller.ID, verified)
	if err != nil {
		return nil, fmt.Errorf("load scope role reviewer: %w", err)
	}
	if !actor.can(id, "scopeRoles:read") {
		return nil, errScopeDenied
	}
	names, err := roleColumn(ctx, tx, `SELECT r.name FROM roles r LEFT JOIN workload_role_scopes s ON r.name=s.role_name
		WHERE s.role_name IS NULL OR s.cluster=? ORDER BY r.name`, id.Cluster)
	if err != nil {
		return nil, fmt.Errorf("list scoped role names: %w", err)
	}
	out := []scopeRoleProjection{}
	for _, name := range names {
		role, err := readWorkloadRole(ctx, tx, name)
		if err != nil {
			return nil, fmt.Errorf("read scope role: %w", err)
		}
		if !role.assignable(id) {
			continue
		}
		projection, err := actor.roleActions(ctx, tx, id, checked, role)
		if err != nil {
			return nil, fmt.Errorf("inspect scope role actions: %w", err)
		}
		out = append(out, projection)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish scope role listing: %w", err)
	}
	// Fleet selection checks can consult the standalone registry's database.
	// Resolve each inventory once, after releasing the SQL read transaction.
	choices := make(map[string][]fleetTargetOption)
	for i, role := range out {
		if !role.Assignable {
			continue
		}
		for key, targets := range role.Selections {
			if _, seen := choices[key]; !seen {
				available, err := h.fleetTargetOptions(ctx, id, []string{key})
				if err != nil && !apierrors.IsForbidden(err) {
					return nil, fmt.Errorf("verify assignable role selections: %w", err)
				}
				choices[key] = available[key]
			}
			for _, target := range targets {
				if !slices.ContainsFunc(choices[key], func(v fleetTargetOption) bool { return v.ID == target }) {
					out[i].Assignable = false
				}
			}
		}
	}
	return out, nil
}

func (a scopeActor) roleActions(ctx context.Context, tx *sql.Tx, id scope.WorkloadIdentity, checked map[scope.WorkloadIdentity]bool, role workloadRole) (scopeRoleProjection, error) {
	p := scopeRoleProjection{workloadRole: role}
	defined := role.Declared != nil && *role.Declared == id
	bind := a.mayBind(id, "bindings:assign")
	edit := defined && a.can(id, "scopeRoles:edit")
	remove := defined && a.can(id, "scopeRoles:delete")
	if !bind && !edit && !remove {
		return p, nil
	}
	ok, err := a.canConvey(ctx, tx, id, role)
	if err != nil || !ok {
		return p, err
	}
	p.Assignable = bind && !slices.ContainsFunc(role.ServerRoles, func(r inheritedRole) bool { return r.Retired })
	if !edit && !remove {
		return p, nil
	}
	assigned, err := scopeAssignees(ctx, tx, role.Name)
	if err != nil {
		return p, fmt.Errorf("load live role assignees: %w", err)
	}
	if remove && len(assigned) == 0 {
		used, err := assignedRole(ctx, tx, role.Name)
		if err != nil {
			return p, err
		}
		p.Deletable = !used
	}
	if edit {
		err = a.checkAssignees(ctx, tx, id, checked, assigned)
		if err != nil && !errors.Is(err, errScopeDenied) && !errors.Is(err, db.ErrPendingAccessReview) {
			return p, fmt.Errorf("verify role editor: %w", err)
		}
		p.Editable = err == nil
	}
	return p, nil
}
