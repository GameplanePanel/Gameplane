package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type accountOwnersKey struct{}

type accountOwners struct {
	runtime  access.Runtime
	ids      map[int64]bool
	revision int64
}

// Inventory once per request, before taking the panel writer lock. Standalone
// registration discovery can use the very same SQLite connection. Never treat
// a partial inventory as evidence that an account has no ownership.
func withAccountOwners(ctx context.Context) context.Context {
	actor := auth.UserFromContext(ctx)
	if actor == nil || actor.IsPrimaryAdmin() {
		return ctx
	}
	return withOwnershipInventory(ctx)
}

// A bearer setup link must be safe to redeem regardless of who issued it.
// The public acceptance route has no signed-in actor.
func withOwnershipInventory(ctx context.Context) context.Context {
	owners := readAccountOwners(ctx, access.RuntimeFrom(ctx))
	return context.WithValue(ctx, accountOwnersKey{}, owners)
}

func readAccountOwners(ctx context.Context, rt *access.Runtime) accountOwners {
	if !accessRuntimeReady(rt) || rt.Registry.Management() == nil {
		return accountOwners{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	owners := accountOwners{runtime: *rt}
	if err := rt.Store.DB.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&owners.revision); err != nil {
		return accountOwners{}
	}
	// Protect both ends of a transfer whose Kubernetes patch may still be
	// in flight. Starting a later transfer invalidates this inventory.
	rows, err := rt.Store.DB.QueryContext(ctx, "SELECT receipt FROM access_owner_transfer_journal")
	if err != nil {
		return accountOwners{}
	}
	defer func() { _ = rows.Close() }()
	owners.ids = make(map[int64]bool)
	for rows.Next() {
		var raw string
		var stamp struct{ BeforeOwnerID, AfterOwnerID int64 }
		if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &stamp) != nil || stamp.AfterOwnerID <= 0 {
			return accountOwners{}
		}
		owners.ids[stamp.BeforeOwnerID], owners.ids[stamp.AfterOwnerID] = true, true
	}
	if rows.Err() != nil || rows.Close() != nil {
		return accountOwners{}
	}
	reg := rt.Registry
	ids := reg.IDs()
	if !reg.Management().IsStandalone() && !slices.Contains(ids, reg.DefaultID()) {
		return accountOwners{}
	}
	if !rt.LocalOnly {
		registrations := reg.Management().Clusters()
		if registrations == nil {
			return accountOwners{}
		}
		list, err := registrations.List(ctx, metav1.ListOptions{})
		if err != nil || list == nil {
			return accountOwners{}
		}
		for i := range list.Items {
			if !slices.Contains(ids, list.Items[i].GetName()) {
				return accountOwners{}
			}
		}
	}
	for _, cluster := range ids {
		if k, ok := reg.Get(cluster); !ok || k == nil || k.Dynamic == nil {
			return accountOwners{}
		}
		before, err := reg.ResolveWorkloadScope(ctx, cluster, "*")
		if err != nil {
			return accountOwners{}
		}
		for _, ns := range scope.AllowedNamespaces {
			servers, err := reg.ListServers(ctx, cluster, ns)
			if err != nil {
				return accountOwners{}
			}
			for i := range servers {
				owner, err := strconv.ParseInt(servers[i].GetAnnotations()[ownerIDAnnotation], 10, 64)
				if err == nil && owner > 0 {
					owners.ids[owner] = true
				}
			}
		}
		if after, err := reg.ResolveWorkloadScope(ctx, cluster, "*"); err != nil || after != before {
			return accountOwners{}
		}
	}
	return owners
}

// A panel account duty confers no authority to convey a workload assignment
// or server ownership. Manual enrollment may exempt just the membership whose
// transfer set has already been checked against this issuer.
func accountWithoutWorkloadAccess(ctx context.Context, q db.Reader, id int64, except access.Target) (bool, error) {
	if q == nil || id <= 0 {
		return false, nil
	}
	var outside bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (
        SELECT 1 FROM user_role_bindings WHERE user_id=? AND binding_kind='workload'
        UNION ALL SELECT 1 FROM server_access_memberships WHERE user_id=?
          AND NOT (registration_uid=? AND namespace_uid=? AND server_uid=? AND server_uid<>'')
    )`, id, id, except.RegistrationUID, except.NamespaceUID, except.UID).Scan(&outside); err != nil {
		return false, fmt.Errorf("check account workload grants: %w", err)
	}
	if outside {
		return false, nil
	}
	return accountWithoutOwnership(ctx, q, id)
}

func accountWithoutOwnership(ctx context.Context, q db.Reader, id int64) (bool, error) {
	rt := access.RuntimeFrom(ctx)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !accessRuntimeReady(rt) || rt.Registry.Management() == nil || q == nil || id <= 0 {
		return false, nil
	}
	owners, ok := ctx.Value(accountOwnersKey{}).(accountOwners)
	if !ok {
		if _, writing := q.(*sql.Tx); writing {
			return false, nil
		}
		owners = readAccountOwners(ctx, rt)
	}
	if owners.runtime != *rt || owners.ids == nil || owners.ids[id] {
		return false, nil
	}
	var revision int64
	if err := q.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&revision); err != nil {
		return false, fmt.Errorf("recheck account ownership revision: %w", err)
	}
	return revision == owners.revision, nil
}
