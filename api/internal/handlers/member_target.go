package handlers

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/go-chi/chi/v5"
)

// Pin identity before waiting for the writer. An ownership transfer uses
// the same lock through the Kubernetes patch. Read the owner and template
// under that lock, even when the UID and spec generation have not changed.
type memberTarget struct {
	client kube.WorkloadClientPin
	target access.Target
}

func pinMemberTarget(ctx context.Context, rt *access.Runtime, cl, ns, name, uid string) (memberTarget, bool) {
	if !accessRuntimeReady(rt) || uid == "" {
		return memberTarget{}, false
	}
	client := rt.Registry.PinWorkloadClient(cl)
	server, err := rt.Resolve(ctx, cl, ns, name)
	if err != nil || server.Target.UID != uid || !client.Current(rt.Registry, cl) {
		return memberTarget{}, false
	}
	return memberTarget{client, server.Target}, true
}

func currentMemberTargets(ctx context.Context, store *db.Store, tx *sql.Tx, pins []memberTarget) ([]access.Server, bool) {
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || rt.Store != store || tx == nil {
		return nil, false
	}
	servers := make([]access.Server, len(pins))
	for i, p := range pins {
		s, err := rt.RefreshIn(ctx, tx, p.client, p.target)
		if err != nil {
			return nil, false
		}
		servers[i] = s
	}
	for _, p := range pins {
		if !p.client.Current(rt.Registry, p.target.Cluster) {
			return nil, false
		}
	}
	return servers, ctx.Err() == nil
}

// A single-server request is already bound by the route middleware.
// Revalidate its original client after any body read or inventory scan.
func memberTransaction(w http.ResponseWriter, r *http.Request, store *db.Store, b access.Binding, write bool) (*sql.Tx, access.Server, bool) {
	ctx, target := r.Context(), b.Server.Target
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || rt.Store != store || !isPanelSession(ctx) {
		return nil, access.Server{}, accountDenied(w, r)
	}
	pin := rt.Registry.PinWorkloadClient(target.Cluster)
	if _, ok := boundWorkload(r, rt.Registry, pin.Client(), target.Namespace, chi.URLParam(r, "name")); !ok || b.Revalidate == nil {
		writeAccessError(w, r, db.ErrAccessConflict)
		return nil, access.Server{}, false
	}
	// Recheck before entering the SQL writer. Distinguish a vanished
	// identity (conflict) from a revoked caller on that same server.
	permitted := b.Revalidate(ctx, b.Snapshot.UserID)
	var tx *sql.Tx
	var err error
	if write {
		tx, err = store.BeginUserManagement(ctx)
	} else {
		tx, err = store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	}
	if err != nil {
		httperr.Write(w, r, err)
		return nil, access.Server{}, false
	}
	live, err := rt.RefreshIn(ctx, tx, pin, target)
	if err != nil {
		_ = tx.Rollback()
		writeAccessError(w, r, db.ErrAccessConflict)
		return nil, access.Server{}, false
	}
	if !permitted {
		_ = tx.Rollback()
		return nil, access.Server{}, accountDenied(w, r)
	}
	return tx, live, true
}
