package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type panelChoiceSet map[string][]string

func panelWorkloadChoice(key string) bool {
	return key == "servers:security" || key == "templates:use" || key == "destinations:use"
}

type panelOptions struct {
	Options map[string][]fleetTargetOption
}

// Resolve live choices before opening the SQL writer. Generations in these
// options identify exact targets; delete/recreate cannot revive an old choice.
func (h *roleHandler) optionsFor(ctx context.Context, keys []string) (panelOptions, error) {
	out := panelOptions{Options: map[string][]fleetTargetOption{}}
	if len(keys) == 0 {
		return out, nil
	}
	caller := auth.UserFromContext(ctx)
	if caller == nil {
		return out, errScopeDenied
	}
	perms, err := auth.LoadPrimaryPerms(ctx, h.db.DB, caller.ID)
	if err != nil {
		return out, err
	}
	u := &auth.User{ID: caller.ID, Perms: perms}
	if !panelCan(u, "roles:read") || !panelCan(u, "roles:manage", "roles:create", "roles:edit") {
		return out, errScopeDenied
	}
	var local []string
	for _, key := range dedupSorted(keys) {
		if !panelKeyGrantable(u, key) {
			continue
		}
		if panelWorkloadChoice(key) {
			local = append(local, key)
		}
		if registrationSelectionKey(key) {
			opts, err := registrationTargetOptions(ctx, h.db.DB, h.clusters, u, key)
			if err != nil {
				return out, err
			}
			out.Options[key] = opts
		}
	}
	if len(local) != 0 {
		resolver, ok := h.clusters.(scope.WorkloadResolver)
		if !ok {
			return out, errScopeChanged
		}
		id, err := resolver.ResolveWorkloadScope(ctx, scope.DefaultCluster, "*")
		if err != nil {
			return out, err
		}

		options, err := (&userHandler{db: h.db, clusters: h.clusters}).targetOptions(ctx, u, id, local, auth.SelectedPrimaryTargets)
		if err != nil {
			return out, err
		}
		for _, key := range local {
			out.Options[key] = options[key]
		}
	}
	return out, nil
}

func (h *roleHandler) selectionOptions(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if !panelCan(u, "roles:read") || !panelCan(u, "roles:manage", "roles:create", "roles:edit") {
		accountDenied(w, r)
		return
	}
	keys := r.URL.Query()["key"]
	if len(keys) == 0 {
		keys = []string{"servers:security", "templates:use", "destinations:use", "cluster:registrations:read", "cluster:remove", "cluster:configureGateway", "cluster:joinNode", "cluster:issueKubeconfig", "cluster:replaceKubeconfig"}
	}
	for _, key := range keys {
		if !panelWorkloadChoice(key) && !registrationSelectionKey(key) {
			workloadError(w, r, errScopeEligibility)
			return
		}
	}
	out, err := h.optionsFor(r.Context(), keys)
	if err != nil {
		workloadError(w, r, err)
		return
	}
	writeJSON(w, out.Options)
}

func (h *roleHandler) selectionInputs(ctx context.Context, role string, request *panelChoiceSet) (panelOptions, error) {
	if request == nil {
		return panelOptions{}, nil
	}
	former, err := readTargetSelections(ctx, h.db.DB, role)
	if err != nil {
		return panelOptions{}, err
	}
	var keys []string
	for key, ids := range *request {
		for _, id := range ids {
			if !slices.Contains(former[key], id) {
				keys = append(keys, key)
				break
			}
		}
	}
	return h.optionsFor(ctx, keys)
}

func panelChoiceCeiling(ctx context.Context, tx db.Reader, u *auth.User, key string, values []string) (bool, error) {
	if u.IsPrimaryAdmin() {
		return true, nil
	}
	if registrationSelectionKey(key) || key == "cluster:register" {
		return registrationSelectionCeiling(ctx, tx, u.ID, key, values)
	}
	if !u.Can(key, false, "", "") {
		return false, nil
	}
	// Primary role choices cover the local workload. A narrower scope binding
	// cannot supply the right to grant targets on a primary role.
	var ownRole string
	if err := tx.QueryRowContext(ctx, "SELECT role FROM users WHERE id=?", u.ID).Scan(&ownRole); err != nil {
		return false, fmt.Errorf("read panel role for selection ceiling: %w", err)
	}
	own, err := readTargetSelections(ctx, tx, ownRole)
	if err != nil {
		return false, err
	}
	allowed := own[key]
	if key == "servers:security" && len(allowed) == 0 {
		def, _ := rbac.LookupFleetPermission(key)
		allowed = def.Selection.Fields
	}
	for _, id := range values {
		if !slices.Contains(allowed, id) {
			return false, nil
		}
	}
	return true, nil
}

// Keep exact selections from an older client that submits only permission
// keys. Only a previously unrestricted security grant can remain unrestricted.
func preparePanelSelections(ctx context.Context, tx *sql.Tx, actor *auth.User, role string, keys []string, request *panelChoiceSet, live panelOptions) (panelChoiceSet, error) {
	prior, err := readTargetSelections(ctx, tx, role)
	if err != nil {
		return nil, err
	}
	oldKeys, err := roleColumn(ctx, tx, "SELECT permission FROM role_permissions WHERE role_name=?", role)
	if err != nil {
		return nil, err
	}
	next := panelChoiceSet{}
	if request != nil {
		for key, ids := range *request {
			if !slices.Contains(keys, key) || !panelWorkloadChoice(key) && !registrationSelectionKey(key) {
				return nil, errScopeEligibility
			}
			next[key] = ids
		}
	} else {
		for key, ids := range prior {
			if slices.Contains(keys, key) {
				next[key] = ids
			}
		}
	}
	var checkKeys []string
	for _, key := range dedupSorted(append(slices.Clone(oldKeys), keys...)) {
		if panelWorkloadChoice(key) || registrationSelectionKey(key) || key == "cluster:register" {
			checkKeys = append(checkKeys, key)
		}
	}
	if len(checkKeys) == 0 {
		return next, nil
	}
	if actor == nil {
		return nil, errScopeDenied
	}
	perms, err := auth.LoadPrimaryPerms(ctx, tx, actor.ID)
	if err != nil {
		return nil, err
	}
	current := auth.User{ID: actor.ID, Perms: perms}
	if !panelCan(&current, "roles:manage", "roles:create", "roles:edit") {
		return nil, errScopeDenied
	}
	for _, key := range checkKeys {
		had, has := slices.Contains(oldKeys, key), slices.Contains(keys, key)
		if key == "cluster:register" {
			ok, err := panelChoiceCeiling(ctx, tx, &current, key, nil)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, errScopeDenied
			}
			continue
		}
		def, _ := rbac.LookupFleetPermission(key)
		vals := next[key]
		old := prior[key]
		if has {
			historical := key == "servers:security" && had && len(old) == 0 && len(vals) == 0
			if !historical {
				if len(vals) == 0 || def.Selection.Validate(vals) != nil {
					return nil, errScopeEligibility
				}
				for _, uid := range vals {
					if !slices.Contains(old, uid) && !slices.ContainsFunc(live.Options[key], func(v fleetTargetOption) bool { return v.ID == uid }) {
						return nil, errScopeChanged
					}
				}
			}
		}
		all := dedupSorted(append(slices.Clone(old), vals...))
		if key == "servers:security" && had && len(old) == 0 {
			all = def.Selection.Fields
		}
		ok, err := panelChoiceCeiling(ctx, tx, &current, key, all)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errScopeDenied
		}
	}
	return next, nil
}

// Replace all selections explicitly because SQLite may have FK cascades disabled.
func saveRoleSelections(ctx context.Context, tx *sql.Tx, role string, choices map[string][]string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM workload_permission_targets WHERE role_name=?", role); err != nil {
		return fmt.Errorf("clear target selections for role %q: %w", role, err)
	}
	for key, ids := range choices {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, "INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES (?,?,?)", role, key, id); err != nil {
				return fmt.Errorf("insert target selection for role %q permission %q: %w", role, key, err)
			}
		}
	}
	return nil
}
