package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Supply the same request dependencies as the authenticated group. Tests
// exercising server routes also install MiddlewareWithServerAccess.
func testRuntimeSession(rt *access.Runtime, actor *auth.User) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := access.WithRuntime(r.Context(), rt)
			if actor != nil {
				ctx = auth.WithUser(ctx, actor)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func workloadTestActor(t *testing.T, store *db.Store, username, role string) *auth.User {
	t.Helper()
	// Parallel archive tests must not change the package-wide hash settings.
	u := &auth.User{Username: username}
	if err := store.DB.QueryRowContext(t.Context(),
		"INSERT INTO users(username,role) VALUES(?,?) RETURNING id", username, role).Scan(&u.ID); err != nil {
		t.Fatal(err)
	}
	bindAccountActor(t, store, u, role)
	return u
}

func TestWorkloadRoutesRejectIncompleteAuthorizationBeforeLookup(t *testing.T) {
	store := newTestStore(t)
	actor := workloadTestActor(t, store, "workload-admin", "admin")
	k := fakeKubeClient()
	reg := clusterTestRegistry(k)
	ready := &access.Runtime{Store: store, Registry: reg}
	r := chi.NewRouter()
	MountResources(r, reg, store)
	MountLifecycle(r, reg)
	MountPods(r, reg, podsControlPlaneNS)
	MountTunnelCredentials(r, reg)
	MountPodEvents(r, reg)
	MountBackupArchives(r, reg, audit.New(store), BackupArchiveConfig{})
	named := []string{"POST /servers/alpha:clone", "GET /servers/alpha/pods",
		"GET /servers/alpha", "GET /servers/alpha/template", "PUT /servers/alpha", "DELETE /servers/alpha",
		"GET /servers/alpha:tunnel-credentials", "PUT /servers/alpha:tunnel-credentials", "DELETE /servers/alpha:tunnel-credentials",
		"POST /servers/alpha:start", "POST /servers/alpha:stop", "POST /servers/alpha:wake", "POST /servers/alpha:restart",
		"GET /servers/alpha/logs/pod/tail?pod=alpha-0", "GET /servers/alpha/events"}
	paths := append([]string{"GET /pods", "GET /pods/alpha-0", "GET /kube-events",
		"GET /servers", "POST /servers",
		"GET /pods?namespace=" + podsControlPlaneNS, "GET /backups/b:download",
		"POST /restores:upload?" + validUploadQuery, "POST /restores/staged:confirm"}, named...)
	for _, resource := range []string{"backups", "schedules", "restores"} {
		base := "/" + resource
		paths = append(paths, "GET "+base, "GET "+base+"/one", "POST "+base, "PUT "+base+"/one", "DELETE "+base+"/one")
	}
	for _, tc := range []struct {
		name string
		rt   *access.Runtime
		user *auth.User
	}{
		{"absent", nil, actor},
		{"anonymous", ready, nil},
		{"anonymous-id", ready, &auth.User{}},
		{"no-store", &access.Runtime{Registry: reg}, actor},
		{"no-database", &access.Runtime{Registry: reg, Store: &db.Store{}}, actor},
		{"no-registry", &access.Runtime{Store: store}, actor},
		{"other-registry", &access.Runtime{Registry: bindingTestRegistry(), Store: store}, actor},
		{"no-binding", ready, actor},
		{"no-dynamic", ready, actor},
		{"no-typed", ready, actor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targets := paths
			switch tc.name {
			case "no-binding":
				targets = named
			case "no-dynamic":
				reg.Set(scope.DefaultCluster, &kube.Client{Typed: k.Typed})
				defer reg.Set(scope.DefaultCluster, k)
			case "no-typed":
				reg.Set(scope.DefaultCluster, &kube.Client{Dynamic: k.Dynamic})
				defer reg.Set(scope.DefaultCluster, k)
			}
			h := testRuntimeSession(tc.rt, tc.user)(r)
			for _, route := range targets {
				method, path, _ := strings.Cut(route, " ")
				req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(`{"newName":"copy"}`))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				if w.Code != http.StatusForbidden {
					t.Fatalf("%s returned %d: %s", route, w.Code, w.Body)
				}
			}
			if len(k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions()) != 0 || len(k.Typed.(*kubefake.Clientset).Actions()) != 0 {
				t.Fatal("an incomplete authorization reached Kubernetes")
			}
		})
	}
}

func TestMissingRuntimeRejectsRecoveryAndCloneChecks(t *testing.T) {
	ctx := auth.WithUser(t.Context(), testAdminUser())
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/alpha:clone", nil)
	src, dst := newUploadServerFixture(nil), newServerObj(scope.DefaultNamespace, "copy")
	k := fakeKubeClient(src)
	if cloned, rejection := prepareClone(req, clusterTestRegistry(k), k, src, "copy", newConfigRuleCache(k), nil); cloned != nil || rejection == nil ||
		cloneStillAuthorized(req, k, src, dst, nil) {
		t.Fatal("unbound clone passed an authorization check")
	}
	backup := newBackupFixture("saved", "Succeeded", "volume-snapshot")
	for _, kind := range []string{"", "unknown", "servers", "backups", "restores", "schedules"} {
		if admitRecovery(req, k, kind, backup, nil, nil) {
			t.Fatalf("unbound %q mutation passed", kind)
		}
		if out, ok := childProjection(req, k, kind, backup); ok || out != nil {
			t.Fatalf("unbound %q projection passed", kind)
		}
		if out, ok := childDelete(req, k, kind, scope.DefaultNamespace, "saved"); ok || out != nil {
			t.Fatalf("unbound %q delete passed", kind)
		}
	}
	if grantArchive(req, k, "backups", "saved", string(backup.GetUID()), "backups.download") ||
		grantArchive(req, k, "servers", "alpha", string(src.GetUID()), "restores.upload") {
		t.Fatal("unbound archive operation passed")
	}
	if _, ok := storedRestoreSource(ctx, nil, 1, scope.DefaultCluster, scope.DefaultNamespace, backup); ok {
		t.Fatal("unbound restore source passed")
	}
}

func TestOwnershipInventoryCannotOutliveItsRuntime(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	id := seedUser(t, store, "ordinary-account", assignedServersOnly, "")
	rt := &access.Runtime{Store: store, Registry: reg}
	cached := withOwnershipInventory(access.WithRuntime(t.Context(), rt))
	if ok, err := accountWithoutOwnership(cached, store.DB, id); err != nil || !ok {
		t.Fatalf("verified inventory denied an ordinary account: %v", err)
	}
	for _, invalid := range []*access.Runtime{nil, {}, {Store: store}, {Registry: reg}, {Store: &db.Store{}, Registry: reg},
		{Store: store, Registry: kube.NewRegistry(scope.DefaultCluster)}} {
		for _, base := range []context.Context{t.Context(), cached} {
			ctx := access.WithRuntime(base, invalid)
			if ok, err := accountWithoutOwnership(ctx, store.DB, id); err != nil || ok {
				t.Fatalf("incomplete runtime returned allowed=%v, err=%v", ok, err)
			}
		}
	}
	switched := access.WithRuntime(cached, &access.Runtime{Store: store, Registry: bindingTestRegistry()})
	if ok, err := accountWithoutOwnership(switched, store.DB, id); err != nil || ok {
		t.Fatalf("accepted another registry's cached inventory: allowed=%v, err=%v", ok, err)
	}
}
