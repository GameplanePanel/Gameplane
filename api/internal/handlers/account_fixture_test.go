package handlers

import (
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func bindAccountActor(t *testing.T, store *db.Store, caller *auth.User, role string) {
	t.Helper()
	pgBind(t, store, caller.ID, role)
	caller.Role = role
	var err error
	caller.Perms, err = auth.LoadPrimaryPerms(t.Context(), store.DB, caller.ID)
	if err != nil {
		t.Fatal(err)
	}
}

func newAdminUsersServer(t *testing.T) (*httptest.Server, *db.Store, *auth.SessionStore) {
	t.Helper()
	caller := &auth.User{}
	srv, store, sessions := newUsersServer(t, caller)
	// A pending admin can exercise account management through this test
	// principal, but cannot satisfy the last-usable-sign-in safeguard.
	caller.ID = seedUser(t, store, "admin-fixture", "admin", "")
	bindAccountActor(t, store, caller, "admin")
	return srv, store, sessions
}
