package handlers

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Verify the actual identities used by this shared definition before opening
// the SQL transaction. A concurrently added binding is absent from verified
// and makes the edit fail closed until the caller retries.
func (h *roleHandler) sharedRoleScopes(req *http.Request, name string) (map[scope.WorkloadIdentity]bool, map[scope.WorkloadIdentity]bool, error) {
	ctx := req.Context()
	assignments, err := scopeAssignees(ctx, h.db.DB, name)
	if err != nil || len(assignments) == 0 {
		return nil, nil, err
	}
	caller := auth.UserFromContext(ctx)
	if caller == nil {
		return nil, nil, errScopeDenied
	}
	acc := &userHandler{db: h.db, clusters: h.clusters}
	actorScopes, err := acc.verifyCaller(ctx, caller.ID)
	if err != nil {
		return nil, nil, err
	}
	all := make([]auth.WorkloadGrants, 0, len(assignments))
	for _, a := range assignments {
		all = append(all, auth.WorkloadGrants{Scope: a.Scope})
	}
	resolver, _ := h.clusters.(scope.WorkloadResolver)
	return actorScopes, auth.VerifiedScopes(ctx, resolver, all), ctx.Err()
}

func sharedEditAllowed(req *http.Request, tx *sql.Tx, name string, update roleUpdateReq, actorScopes, live map[scope.WorkloadIdentity]bool) error {
	ctx := req.Context()
	assignments, err := scopeAssignees(ctx, tx, name)
	if err != nil || len(assignments) == 0 {
		return err
	}
	caller := auth.UserFromContext(ctx)
	if caller == nil {
		return errScopeDenied
	}
	actor, err := currentScopeActor(ctx, tx, caller.ID, actorScopes)
	if err != nil {
		return err
	}
	prior, err := readWorkloadRole(ctx, tx, name)
	if err != nil {
		return err
	}
	next := prior
	if update.Selections != nil {
		next.Selections = *update.Selections
	}
	if update.Permissions != nil {
		next.Permissions = *update.Permissions
	}
	for _, a := range assignments {
		if !live[a.Scope] || !actor.can(a.Scope, "scopeRoles:edit") || !actor.can(a.Scope, "scopeRoles:read") || !actor.can(a.Scope, "bindings:read") {
			return errScopeDenied
		}
		if err := sharedRoleCeiling(ctx, tx, actor, a, prior, next); err != nil {
			return err
		}
	}
	return nil
}

func sharedRoleCeiling(ctx context.Context, tx *sql.Tx, actor scopeActor, a scopeAssignee, prior, next workloadRole) error {
	if !next.eligible(a.Scope) {
		return errScopeEligibility
	}
	for _, r := range []workloadRole{prior, next} {
		ok, err := actor.canConvey(ctx, tx, a.Scope, r)
		if err != nil {
			return err
		}
		if !ok {
			return errScopeDenied
		}
	}
	return db.CheckScopeAssignmentGuards(ctx, tx, actor.user.ID, a.UserID, a.Scope.Cluster, a.Scope.Namespace, a.Scope.RegistrationUID, a.Scope.NamespaceUID, actor.user.IsPrimaryAdmin())
}
