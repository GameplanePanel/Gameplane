package access

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// ScopeBlocks checks whether delegating the proposed permissions across a
// scope would transfer a Blocked right. A role Block is relevant only when
// the actor holds the role directly at a candidate target or inherits it in
// an overlapping scope. A template role may match a future server.
func ScopeBlocks(ctx context.Context, q db.Reader, actorID int64, target scope.WorkloadIdentity, proposed []sa.Grant, fleetKeys ...string) ([]Source, error) {
	if !target.Verified() || actorID <= 0 {
		return nil, fmt.Errorf("unverified delegation target")
	}
	checks, err := withViews(proposed)
	if err != nil {
		return nil, err
	}
	broad := broadActions(fleetKeys)
	rows, err := q.QueryContext(ctx, `SELECT x.id,x.action,x.selectors,x.namespace,x.subject_role
		FROM access_blocks x WHERE x.cluster=? AND (?='*' OR x.namespace=?)
		AND (x.subject_user=? OR (
			x.subject_role IS NOT NULL AND (
				EXISTS(SELECT 1 FROM server_access_member_roles m JOIN server_access_memberships d
					ON m.user_id=d.user_id AND m.registration_uid=d.registration_uid AND m.namespace_uid=d.namespace_uid AND m.server_uid=d.server_uid
					WHERE m.user_id=? AND m.role_id=x.subject_role AND m.registration_uid=? AND d.cluster=x.cluster AND d.namespace=x.namespace
					AND (?='*' OR m.namespace_uid=?) AND (x.server_name='' OR d.server_name=x.server_name))
				OR EXISTS(SELECT 1 FROM user_role_bindings b JOIN workload_role_inheritance i ON i.role_name=b.role_name
					LEFT JOIN workload_role_scopes s ON s.role_name=b.role_name
					WHERE b.user_id=? AND b.binding_kind='workload' AND b.cluster=x.cluster AND b.registration_uid=?
					AND (b.namespace='*' OR (b.namespace=x.namespace AND (?='*' OR b.namespace_uid=?)))
					AND (s.role_name IS NULL OR (s.registration_uid=b.registration_uid AND s.cluster=b.cluster
						AND (s.namespace='*' OR (s.namespace=b.namespace AND s.namespace_uid=b.namespace_uid))))
					AND i.server_role_id=x.subject_role)
			)
		)) ORDER BY x.id`,
		target.Cluster, target.Namespace, target.Namespace, actorID, actorID, target.RegistrationUID, target.Namespace, target.NamespaceUID,
		actorID, target.RegistrationUID, target.Namespace, target.NamespaceUID)
	if err != nil {
		return nil, fmt.Errorf("check scope Blocks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var found []Source
	for rows.Next() {
		var id, action, raw, ns string
		var role *string
		if err := rows.Scan(&id, &action, &raw, &ns, &role); err != nil {
			return nil, fmt.Errorf("scan scope Block: %w", err)
		}
		var sels []sa.Selector
		if err := json.Unmarshal([]byte(raw), &sels); err != nil {
			return nil, fmt.Errorf("read scope Block selectors: %w", err)
		}
		b := sa.Grant{Action: action, Selectors: sels}
		if err := sa.ValidateGrant(b); err != nil {
			return nil, err
		}
		if broad[action] || slices.ContainsFunc(checks, func(g sa.Grant) bool { return grantsOverlap(b, g) }) {
			source := Source{Kind: "block", ID: id, Scope: target.Cluster + "/" + ns}
			if role != nil {
				source.Role = *role
			}
			found = append(found, source)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate scope Blocks: %w", err)
	}
	return found, nil
}

// A historical broad key can convey a Blocked action only through a
// covered baseline operation. Include its view dependencies conservatively.
func broadActions(keys []string) map[string]bool {
	result := map[string]bool{}
	var add func(string)
	add = func(id string) {
		if result[id] {
			return
		}
		result[id] = true
		a, _ := sa.Lookup(id)
		for _, dep := range a.Required {
			add(dep)
		}
	}
	for entry, key := range historical {
		if slices.Contains(keys, key) {
			add(entry.action)
		}
	}
	if slices.Contains(keys, "servers:inventory") {
		add("server.view")
	}
	if slices.Contains(keys, "servers:security") {
		add("settings.security.edit")
	}
	return result
}

func grantsOverlap(block, requested sa.Grant) bool {
	// Direct and scoped delegation use the same field-specific holds as
	// dispatch. A dedicated mutation cannot forward a blocked field edit.
	if block.Action == "settings.networking.edit" && requested.Action != block.Action {
		a, ok := sa.Lookup(requested.Action)
		if !ok || a.ViewField == "" {
			return false
		}
		requested = sa.Grant{Action: block.Action, Selectors: []sa.Selector{{Field: a.ViewField}}}
	}
	if block.Action != requested.Action {
		return false
	}
	if len(block.Selectors) == 0 {
		return true
	}
	for _, a := range block.Selectors {
		for _, b := range requested.Selectors {
			// A stale Block may cover this path/field on a verified
			// replacement even if its previous mapping was different.
			if a.Template != "" && b.Template != "" {
				b.Template, b.Definition = a.Template, a.Definition
			}
			if (sa.Grant{Action: block.Action, Selectors: []sa.Selector{a}}).Covers(b) ||
				(sa.Grant{Action: block.Action, Selectors: []sa.Selector{b}}).Covers(a) {
				return true
			}
		}
	}
	return false
}

// GrantViews returns the exact prerequisites, including field or path
// selectors, that the delegate must hold before passing on a grant.
func GrantViews(grant sa.Grant) ([]sa.Grant, error) {
	checks, err := withViews([]sa.Grant{grant})
	if err != nil {
		return nil, fmt.Errorf("compute server grant prerequisites: %w", err)
	}
	return checks[1:], nil
}

func withViews(grants []sa.Grant) ([]sa.Grant, error) {
	out := append([]sa.Grant(nil), grants...)
	for i := 0; i < len(out); i++ {
		g := out[i]
		if err := sa.ValidateGrant(g); err != nil {
			return nil, err
		}
		a, _ := sa.Lookup(g.Action)
		for _, id := range a.Required {
			dep := sa.Grant{Action: id}
			view, _ := sa.Lookup(id)
			if view.SelectorKind != sa.NoSelector {
				dep.Selectors = g.Selectors
				if a.ViewField != "" {
					dep.Selectors = []sa.Selector{{Field: a.ViewField}}
				}
			}
			out = append(out, dep)
		}
	}
	return out, nil
}
