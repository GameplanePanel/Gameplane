package handlers

import (
	"database/sql"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/go-chi/chi/v5"
)

// MountMemberOptions publishes choices and dependencies for the bound server.
func MountMemberOptions(r chi.Router, store *db.Store) {
	r.Get("/servers/{name}/access/members/options", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		b, ok := access.ServerFrom(ctx)
		u := auth.UserFromContext(ctx)
		if !ok || u == nil {
			http.NotFound(w, r)
			return
		}
		cfg := memberEnrollmentConfig()
		localSetup := cfg.loginURL != "" && auth.NewRegistry(store, nil, nil, "", nil).LocalEnabled(ctx)
		server, err := freshMemberServer(ctx, b.Server)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		tx, err := store.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
		if err != nil {
			httperr.Write(w, r, fmt.Errorf("begin member options snapshot: %w", err))
			return
		}
		defer func() { _ = tx.Rollback() }()
		primary, ok := primaryActor(w, r, tx)
		if !ok {
			return
		}
		actor, err := access.LoadIn(ctx, tx, u.ID, server.Target)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		req := access.Request{Action: "members.view", Operation: access.Projection("members.view")}
		if actor.Decide(req, server.Gates(ctx)).Status != access.Permitted {
			http.NotFound(w, r)
			return
		}
		out, err := access.Options(ctx, tx, server, actor)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if out.Management["invite"] {
			out.Management["listAccounts"] = panelCan(primary, "users:list", "users:read")
			out.Management["lookupAccounts"] = panelCan(primary, "users:lookup", "users:read")
			canInvite := panelCan(primary, "users:invite", "users:manage") && out.Management["lookupAccounts"]
			out.Management["inviteAccounts"] = canInvite
			out.Management["setupLinks"] = canInvite && localSetup && panelCan(primary, "users:create", "users:manage")
			out.Management["emailInvites"] = canInvite && localSetup && cfg.smtp != nil
		}
		writeJSON(w, out)
	})
}
