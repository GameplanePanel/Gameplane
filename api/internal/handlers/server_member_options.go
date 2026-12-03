package handlers

import (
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
		tx, err := store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		actor, err := access.LoadIn(ctx, tx, u.ID, b.Server.Target)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		req := access.Request{Action: "members.view", Operation: access.Projection("members.view")}
		if actor.Decide(req, b.Server.Gates(ctx)).Status != access.Permitted {
			http.NotFound(w, r)
			return
		}
		out, err := access.Options(ctx, tx, b.Server, actor)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		writeJSON(w, out)
	})
}
