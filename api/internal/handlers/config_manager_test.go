package handlers

import (
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/go-chi/chi/v5"
)

func TestAuthChangeCannotRemoveLastUsableDelegatedManager(t *testing.T) {
	store := newTestStore(t)
	seedRole(t, store, "manager", "users:manage", "users:read")
	mgr := &auth.User{ID: seedUser(t, store, "last-manager", "manager", "test-password")}
	bindAccountActor(t, store, mgr, "manager")
	store.HelmOIDCIssuer = "https://unlinked.example"
	r := chi.NewRouter()
	r.Use(settingsAdminSession(t, store, fakeKubeClient()))
	MountConfig(r, store, nil, true, "", nil)
	body := map[string]any{"providers": []any{map[string]any{"kind": "local", "name": "local", "enabled": false}}}
	rr := doWithUser(t, r, http.MethodPut, "/admin/config/auth", body, nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("disabled the last usable sign-in: %d %s", rr.Code, rr.Body)
	}
	local, _, err := store.EnabledSignIns(t.Context(), store.DB)
	if err != nil || !local {
		t.Fatalf("failed change persisted: local=%v err=%v", local, err)
	}
}
