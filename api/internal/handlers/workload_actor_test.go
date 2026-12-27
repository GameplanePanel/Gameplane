package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCurrentWorkloadActorChecksCredentialCeilingAndLiveIdentity(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	rt := &access.Runtime{Store: store, Registry: reg}
	admin := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	ns := scope.DefaultNamespace
	k, _ := reg.Get("remote")
	actor := loadedBindingUser(t, sessions, admin)
	ctx := auth.WithUser(t.Context(), actor)
	active, err := currentWorkloadActor(ctx, rt, k, "remote", ns)
	if err != nil || !active.IsPrimaryAdmin() || active.ID != admin {
		t.Fatalf("current primary administrator: %+v %v", active, err)
	}
	restricted := &auth.User{ID: admin, Perms: map[string]map[string]map[string]struct{}{"remote": {ns: {"destinations:read": {}}}}}
	active, err = currentWorkloadActor(auth.WithUser(t.Context(), restricted), rt, k, "remote", ns)
	if err != nil || !active.Can("destinations:read", true, "remote", ns) || active.IsPrimaryAdmin() || active.Can("destinations:delete", true, "remote", ns) {
		t.Fatalf("credential ceiling widened: %+v %v", active, err)
	}
	if _, err := currentWorkloadActor(ctx, rt, reg.Default(), "remote", ns); !errors.Is(err, errScopeChanged) {
		t.Fatalf("foreign client: %v", err)
	}
	if _, err := currentWorkloadActor(t.Context(), rt, k, "remote", ns); !errors.Is(err, errScopeDenied) {
		t.Fatalf("anonymous: %v", err)
	}
	seedRole(t, store, "destination-reader", "destinations:read")
	user := seedUser(t, store, "destination-reader", assignedServersOnly, "reader-fixture-password")
	pgBind(t, store, user, assignedServersOnly)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
		VALUES(?, 'destination-reader', 'remote', ?, 'workload', 'remote-generation', ?)`, user, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	ctx = auth.WithUser(t.Context(), loadedBindingUser(t, sessions, user))
	active, err = currentWorkloadActor(ctx, rt, k, "remote", ns)
	if err != nil || !active.Can("destinations:read", true, "remote", ns) || active.Can("destinations:read", true, "remote", "*") {
		t.Fatalf("exact reader: %+v %v", active, err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE user_role_bindings SET namespace='*', namespace_uid='' WHERE user_id=? AND binding_kind='workload'", user); err != nil {
		t.Fatal(err)
	}
	active, err = currentWorkloadActor(ctx, rt, k, "remote", ns)
	if err != nil || !active.Can("destinations:read", true, "remote", ns) || active.Can("destinations:read", true, "remote", "*") || active.Can("destinations:read", true, "remote", "other") {
		t.Fatalf("lost the original exact-namespace ceiling on promotion: %v", err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE user_role_bindings SET namespace=?, namespace_uid=? WHERE user_id=? AND binding_kind='workload'", ns, "uid-"+ns, user); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", user); err != nil {
		t.Fatal(err)
	}
	if current, err := currentWorkloadActor(ctx, rt, k, "remote", ns); err == nil && current.Can("destinations:read", true, "remote", ns) {
		t.Fatal("suspended user retained request grant")
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", user); err != nil {
		t.Fatal(err)
	}
	namespaces := k.Typed.CoreV1().Namespaces()
	live, err := namespaces.Get(t.Context(), ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live.UID = "new-namespace"
	if _, err := namespaces.Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if current, err := currentWorkloadActor(ctx, rt, k, "remote", ns); err == nil && current.Can("destinations:read", true, "remote", ns) {
		t.Fatal("exact grant followed a replacement namespace")
	}
}

func TestWorkloadCredentialRecheckedOnLiveSnapshot(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	rt := &access.Runtime{Store: store, Registry: reg}
	admin := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	k := reg.Default()
	const ns = scope.DefaultNamespace
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=17 WHERE id=?", admin); err != nil {
		t.Fatal(err)
	}
	authenticated := func(cookie, token string) context.Context {
		t.Helper()
		var captured context.Context
		handler := sessions.Authenticate(sessions.MCPTokenGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured = r.Context()
			w.WriteHeader(http.StatusNoContent)
		})))
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/backup-destinations", nil)
		if cookie != "" {
			request.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		} else {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		if rec.Code != http.StatusNoContent || captured == nil {
			t.Fatalf("credential fixture: %d %s", rec.Code, rec.Body)
		}
		return captured
	}
	checkDenied := func(request context.Context) {
		t.Helper()
		if active, err := currentWorkloadActor(request, rt, k, scope.DefaultCluster, ns); !errors.Is(err, errScopeDenied) || active != nil {
			t.Fatalf("stale credential produced a workload actor: %v", err)
		}
	}
	cookie, _, err := sessions.Create(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	browser := authenticated(cookie, "")
	active, err := currentWorkloadActor(browser, rt, k, scope.DefaultCluster, ns)
	if err != nil || !active.IsPrimaryAdmin() {
		t.Fatalf("live browser session: %v", err)
	}
	checkDenied(auth.WithSFTPCaller(browser, auth.SFTPCaller{SessionID: 42, Cluster: scope.DefaultCluster}))
	seedRole(t, store, "destination-browser", "destinations:read")
	pgBind(t, store, admin, "destination-browser")
	active, err = currentWorkloadActor(browser, rt, k, scope.DefaultCluster, ns)
	if err != nil || active.Role != "destination-browser" || active.IsPrimaryAdmin() || !active.Can("destinations:read", true, scope.DefaultCluster, ns) || active.Can("destinations:delete", true, scope.DefaultCluster, ns) {
		t.Fatalf("demotion did not narrow request authority: %v", err)
	}
	if err := sessions.DeleteForUser(ctx, admin); err != nil {
		t.Fatal(err)
	}
	checkDenied(browser)
	pgBind(t, store, admin, "admin")
	issue := func(name string) (auth.MCPToken, context.Context) {
		t.Helper()
		tok, raw, err := sessions.CreateMCPToken(ctx, admin, name, 7)
		if err != nil {
			t.Fatal(err)
		}
		return tok, authenticated("", raw)
	}
	first, firstCtx := issue("reader")
	second, secondCtx := issue("other")
	active, err = currentWorkloadActor(firstCtx, rt, k, scope.DefaultCluster, ns)
	if err != nil || active.IsPrimaryAdmin() || !active.Can("destinations:read", true, scope.DefaultCluster, ns) ||
		active.Can("destinations:edit", true, scope.DefaultCluster, ns) || active.Can("destinations:manage", true, scope.DefaultCluster, ns) ||
		active.Can("sftp:tokens:read", true, scope.DefaultCluster, ns) || active.Can("captures:server:download", true, scope.DefaultCluster, ns) {
		t.Fatalf("MCP workload view exceeded its credential: %v", err)
	}
	checkDenied(auth.WithMCPToken(firstCtx, second.ID))
	if err := sessions.RevokeMCPToken(ctx, admin, first.ID); err != nil {
		t.Fatal(err)
	}
	checkDenied(firstCtx)
	if _, err := currentWorkloadActor(secondCtx, rt, k, scope.DefaultCluster, ns); err != nil {
		t.Fatalf("sibling token revoked: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE mcp_tokens SET expires_at=? WHERE id=?", time.Now().UTC().Format(time.RFC3339), second.ID); err != nil {
		t.Fatal(err)
	}
	checkDenied(secondCtx)
	_, changedEpoch := issue("prior-epoch")
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", admin); err != nil {
		t.Fatal(err)
	}
	checkDenied(changedEpoch)
}
