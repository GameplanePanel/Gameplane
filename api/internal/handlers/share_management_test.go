package handlers

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func verifyDeniedShareManagement(t *testing.T, f sharePolicyFixture, h http.Handler, owner *auth.User, wantRead, wantWrite int) {
	t.Helper()
	link, err := f.store.LookupShareLink(t.Context(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/servers/arena:shares", nil},
		{http.MethodPost, "/servers/arena:shares", map[string]bool{"neverExpires": true}},
		{http.MethodPatch, "/servers/arena/shares/" + link.ID, map[string]bool{"canStart": false}},
		{http.MethodDelete, "/servers/arena/shares/" + link.ID, nil},
	} {
		status, body := shareReq(t, h, tc.method, tc.path, tc.body, owner, "")
		want := wantWrite
		if tc.method == http.MethodGet {
			want = wantRead
		}
		if status != want || bytes.Contains(body, []byte(`"token"`)) || bytes.Contains(body, []byte(link.ID)) != (want == http.StatusOK) {
			t.Fatalf("%s: status %d, want %d and matching link visibility", tc.method, status, want)
		}
	}
	if links, err := f.store.ListShareLinks(t.Context(), scope.DefaultCluster, f.game.GetNamespace(), f.game.GetName()); err != nil || len(links) != 1 {
		t.Fatalf("denied creation left %d links: %v", len(links), err)
	}
	if current, err := f.store.LookupShareLink(t.Context(), f.token); err != nil || !current.CanStart {
		t.Fatalf("denied mutation changed original link: %v", err)
	}
}

func TestShareManagementRequiresOriginalRuntimeAndBinding(t *testing.T) {
	f := newSharePolicyFixture(t, false, true)
	owner := &auth.User{ID: f.owner, Role: "admin"}
	for _, tc := range []struct {
		name string
		rt   *access.Runtime
		want int
	}{
		{"absent", nil, http.StatusForbidden},
		{"missing store", &access.Runtime{Registry: f.reg}, http.StatusForbidden},
		{"missing database", &access.Runtime{Registry: f.reg, Store: &db.Store{}}, http.StatusForbidden},
		{"wrong store", &access.Runtime{Registry: f.reg, Store: newTestStore(t)}, http.StatusForbidden},
		{"wrong registry", &access.Runtime{Registry: bindingTestRegistry(), Store: f.store}, http.StatusForbidden},
		{"no target binding", &access.Runtime{Registry: f.reg, Store: f.store}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := chi.NewRouter()
			r.Use(testRuntimeSession(tc.rt, owner))
			MountShareLinks(r, f.reg, f.store)
			before := kubeClientCalls(t, f.reg.Default())
			verifyDeniedShareManagement(t, f, r, owner, tc.want, tc.want)
			if kubeClientCalls(t, f.reg.Default()) != before {
				t.Fatal("incomplete authorization reached Kubernetes")
			}
		})
	}
}

func TestPersonalSharesRejectServiceCredentials(t *testing.T) {
	f := newSharePolicyFixture(t, false, true)
	rt := &access.Runtime{Registry: f.reg, Store: f.store}
	sessions := auth.NewSessionStore(f.store)
	sessions.SetWorkloadPolicy(f.reg, rbac.WorkloadPermissionAllowed)
	_, mcp, err := sessions.CreateMCPToken(t.Context(), f.owner, "personal-share-test", 7)
	if err != nil {
		t.Fatal(err)
	}
	sftp, _, err := sessions.IssueSFTPSession(t.Context(), f.owner, scope.DefaultCluster, "password", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the handler's own browser requirement with valid credentials
	// even if a caller mounted the routes without the usual token guards.
	direct := chi.NewRouter()
	direct.Use(sessions.Authenticate, testRuntimeSession(rt, nil))
	MountShareLinks(direct, f.reg, f.store)
	for mode, token := range map[string]string{"mcp": mcp, "sftp": sftp} {
		t.Run(mode, func(t *testing.T) {
			for _, router := range []http.Handler{mountSharesRouter(f.reg, f.store), direct} {
				h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					req.Header.Set("Authorization", "Bearer "+token)
					router.ServeHTTP(w, req)
				})
				verifyDeniedShareManagement(t, f, h, nil, http.StatusForbidden, http.StatusForbidden)
			}
		})
	}
}

func TestShareManagementRechecksPersonalAccess(t *testing.T) {
	for _, mode := range []string{"blocked", "nonowner-admin", "revoked-in-write"} {
		t.Run(mode, func(t *testing.T) {
			f := newSharePolicyFixture(t, false, false)
			caller := &auth.User{ID: f.owner}
			h := mountSharesRouter(f.reg, f.store)
			read, write := http.StatusNotFound, http.StatusNotFound
			switch mode {
			case "blocked":
				f.block(t, "server.view", "[]")
			case "nonowner-admin":
				caller.ID = bindingTestAdmin(t, f.store)
				read, write = http.StatusForbidden, http.StatusForbidden
			case "revoked-in-write":
				// Revoke the exact browser session inside each attempted SQL
				// mutation. Rollback must restore both it and the original link.
				f.exec(t, `CREATE TRIGGER revoke_on_share_create AFTER INSERT ON share_links
					BEGIN DELETE FROM sessions WHERE user_id = NEW.created_by; END`)
				f.exec(t, `CREATE TRIGGER revoke_on_share_edit AFTER UPDATE OF can_start, revoked_at ON share_links
					BEGIN DELETE FROM sessions WHERE user_id = NEW.created_by; END`)
				// A read does not fire a write trigger.
				read = http.StatusOK
			}
			verifyDeniedShareManagement(t, f, h, caller, read, write)
		})
	}
}

func TestPublicShareWakeRequiresResourceVersion(t *testing.T) {
	f := newSharePolicyFixture(t, false, false)
	f.game.SetResourceVersion("")
	f.reg.Set(scope.DefaultCluster, shareTestClient(f.game))
	if f.call(t, http.MethodGet, http.StatusOK).CanStart {
		t.Fatal("advertised an unversioned wake")
	}
	f.call(t, http.MethodPost, http.StatusNotFound)
	for _, action := range f.reg.Default().Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
		if action.GetVerb() == "patch" {
			t.Fatal("unversioned wake reached Kubernetes")
		}
	}
}
