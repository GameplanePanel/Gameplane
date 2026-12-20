package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A settings transaction must belong to the store that authenticated the
// actor. Two installations can have identical user IDs and role names.
func settingsStore(store *db.Store, sources ...*db.Store) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			rt := access.RuntimeFrom(ctx)
			if !accessRuntimeReady(rt) || rt.Store != store || !isPanelSession(ctx) || auth.UserFromContext(ctx).ID <= 0 || ctx.Err() != nil {
				accountDenied(w, req)
				return
			}
			for _, source := range sources {
				if source != store {
					accountDenied(w, req)
					return
				}
			}
			next.ServeHTTP(w, req)
		})
	}
}

// Keep the initiating browser as a ceiling and recheck the live session and
// primary role after slow reads. Config writes pass their locked transaction.
// Secret operations finish their SQL snapshot before calling the vault.
func currentSettingsActor(ctx context.Context, tx *sql.Tx) *auth.User {
	if !isPanelSession(ctx) || ctx.Err() != nil {
		return nil
	}
	caller := auth.UserFromContext(ctx)
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || caller.ID <= 0 {
		return nil
	}
	if tx == nil {
		snapshot, err := rt.Store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
		if err != nil {
			return nil
		}
		defer func() { _ = snapshot.Rollback() }()
		tx = snapshot
	}
	role, err := auth.WorkloadCredentialRole(ctx, tx)
	if err != nil {
		return nil
	}
	perms, err := auth.LoadPrimaryPerms(ctx, tx, caller.ID)
	if err != nil {
		return nil
	}
	live := &auth.User{ID: caller.ID, Role: role, Perms: perms}
	if live.IsPrimaryAdmin() {
		return caller
	}
	if caller.IsPrimaryAdmin() {
		return live
	}
	grants := make(map[string]struct{})
	for key := range caller.Perms[scope.DefaultCluster]["*"] {
		if strings.HasPrefix(key, "config:") && live.Can(key, false, "", "") {
			grants[key] = struct{}{}
		}
	}
	live.Perms = map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": grants}}
	return live
}

func managementClient(ctx context.Context) *kube.Client {
	if rt := access.RuntimeFrom(ctx); rt != nil && rt.Registry != nil {
		return rt.Registry.Management()
	}
	return nil
}

func currentCredentialTarget(ctx context.Context, expected *kube.Client) bool {
	return ctx.Err() == nil && accessRuntimeReady(access.RuntimeFrom(ctx)) && expected != nil && managementClient(ctx) == expected
}

func currentSectionEditor(ctx context.Context, tx *sql.Tx, section string) *auth.User {
	actor := currentSettingsActor(ctx, tx)
	if !rbac.SectionAllowed(actor, section, "manage") {
		return nil
	}
	return actor
}
