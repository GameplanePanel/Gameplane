package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
)

func TestAccountSuspensionThroughAuthenticatedRoutes(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	seedRole(t, store, "responder", "users:disable")
	actor := seedUser(t, store, "responder", "responder", "password-for-responder")
	target := seedUser(t, store, "alex", assignedServersOnly, "password-for-alex")
	for id, role := range map[int64]string{actor: "responder", target: assignedServersOnly} {
		if err := store.SetClusterRoleBinding(ctx, nil, id, "local", role); err != nil {
			t.Fatal(err)
		}
	}
	sessions := auth.NewSessionStore(store)
	actorCookie, csrf, err := sessions.Create(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	targetCookie, _, err := sessions.Create(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	_, mcp, err := sessions.CreateMCPToken(ctx, target, "readonly", 7)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(sessions.Authenticate)
	router.Use(rbac.Middleware(nil))
	MountUsers(router, store, sessions, testClusterLister{})
	path := "/users/" + strconv.FormatInt(target, 10)
	call := func(method, endpoint, credential string, bearer bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, endpoint, nil)
		if bearer {
			req.Header.Set("Authorization", "Bearer "+credential)
		} else {
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: credential})
		}
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Fatalf("%s %s returned %d: %s (want %d)", method, endpoint, rr.Code, rr.Body.String(), want)
		}
		return rr
	}
	call("POST", path+"/disable", actorCookie, false, 403)
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES ('responder','users:profile:read')"); err != nil {
		t.Fatal(err)
	}
	profileEditable := func(id int64, want bool) {
		t.Helper()
		path := "/users/" + strconv.FormatInt(id, 10)
		rr := call(http.MethodGet, path+"/profile", actorCookie, false, http.StatusOK)
		var profile map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &profile); err != nil || profile["editable"] != want {
			t.Fatalf("editable=%v, want %v: %s", profile["editable"], want, rr.Body)
		}
	}
	profileEditable(target, true)
	call(http.MethodPost, "/users/"+strconv.FormatInt(actor, 10)+"/disable", actorCookie, false, http.StatusForbidden)
	admin := seedUser(t, store, "protected-admin", "admin", "password-for-admin")
	pgBind(t, store, admin, "admin")
	profileEditable(admin, false)
	call(http.MethodPost, "/users/"+strconv.FormatInt(admin, 10)+"/disable", actorCookie, false, http.StatusForbidden)
	call("GET", "/users", actorCookie, false, 403)
	call("POST", path+"/disable", actorCookie, false, 204)
	call("GET", "/users/me", targetCookie, false, 401)
	call("GET", "/users/me", mcp, true, 401)
	tokens, err := sessions.ListMCPTokens(ctx, target)
	if err != nil || len(tokens) != 1 || tokens[0].RevokedAt == nil {
		t.Fatalf("an invalidated token still appeared active: %+v err=%v", tokens, err)
	}
	login := func(want int) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "POST", "/auth/login", strings.NewReader(`{"username":"alex","password":"password-for-alex"}`))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		auth.NewLocal(store).HandleLogin(sessions, nil).ServeHTTP(rr, req)
		if rr.Code != want {
			t.Fatalf("local login returned %d: %s, want %d", rr.Code, rr.Body.String(), want)
		}
	}
	login(401)
	call("POST", path+"/enable", actorCookie, false, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE role_permissions SET permission='users:enable' WHERE role_name='responder' AND permission='users:disable'"); err != nil {
		t.Fatal(err)
	}
	call("POST", path+"/enable", actorCookie, false, 204)
	call("POST", path+"/disable", actorCookie, false, 403)
	call("GET", "/users/me", targetCookie, false, 401)
	call("GET", "/users/me", mcp, true, 401)
	login(200)
	var profile map[string]any
	rr := call("GET", path+"/profile", actorCookie, false, 200)
	if err := json.Unmarshal(rr.Body.Bytes(), &profile); err != nil || profile["suspended"] != false {
		t.Fatalf("profile=%s, err=%v", rr.Body, err)
	}
}
