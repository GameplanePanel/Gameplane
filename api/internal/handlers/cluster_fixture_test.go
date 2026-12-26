package handlers

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func fixtureRegistration(name string, spec, status map[string]any) *unstructured.Unstructured {
	row := newCluster(name, spec, status)
	row.SetUID(types.UID(name + "-generation"))
	row.SetResourceVersion("1")
	return row
}

// Verification may read registration and namespace identity, but must never
// read another cluster's inventory.
func inventoryDataCalls(t *testing.T, k *kube.Client) int {
	t.Helper()
	count := 0
	for _, a := range k.Typed.(*kubefake.Clientset).Actions() {
		if !a.Matches("get", "namespaces") {
			count++
		}
	}
	for _, a := range k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
		if !a.Matches("get", "clusters") {
			count++
		}
	}
	return count
}

var clusterFixtureSequence atomic.Int64

func TestClusterFixtureGeneratedIDsSQLite(t *testing.T) {
	checkClusterFixtureGeneratedIDs(t, newTestStore(t))
}

func checkClusterFixtureGeneratedIDs(t *testing.T, store *db.Store) {
	t.Helper()
	rt := &access.Runtime{Registry: bindingTestRegistry(), Store: store}
	first, _ := fixturePrincipal(t.Context(), t, rt, testAdminUser())
	reader := workloadTestActor(t, store, "rotation-reader", "viewer")
	second, _ := fixturePrincipal(t.Context(), t, rt, testAdminUser())

	seen := map[int64]bool{}
	for _, actor := range []*auth.User{first, reader, second} {
		if actor.ID <= 0 || seen[actor.ID] {
			t.Fatalf("invalid or reused fixture ID %d for %s", actor.ID, actor.Username)
		}
		seen[actor.ID] = true
		var username string
		if err := store.DB.QueryRowContext(t.Context(), "SELECT username FROM users WHERE id=?", actor.ID).Scan(&username); err != nil || username != actor.Username {
			t.Fatalf("fixture ID %d resolves to %q, want %q, err=%v", actor.ID, username, actor.Username, err)
		}
	}
}

// Each request describes a distinct test principal. Translate old synthetic
// wildcard fixtures into explicit grants on the registered workloads. Keep
// panel duties in the primary binding and authenticate the resulting cookie.
func fixturePrincipal(ctx context.Context, t *testing.T, rt *access.Runtime, source *auth.User) (*auth.User, func(http.Handler) http.Handler) {
	t.Helper()
	actor := &auth.User{Username: fmt.Sprintf("cluster-actor-%d", clusterFixtureSequence.Add(1)), Role: source.Role, Perms: map[string]map[string]map[string]struct{}{}}
	var primary []string
	for cluster, namespaces := range source.Perms {
		if cluster == "*" {
			if _, admin := namespaces["*"]["*"]; admin {
				actor.Role = "admin"
				break
			}
			for _, cl := range rt.Registry.IDs() {
				actor.Perms[cl] = namespaces
			}
			continue
		}
		actor.Perms[cluster] = namespaces
		if cluster == scope.DefaultCluster {
			keys := namespaces["*"]
			if _, wildcard := keys["*"]; !wildcard && len(keys) > 0 {
				primary = slices.Collect(maps.Keys(keys))
			}
		}
	}
	session := fleetSessionContext(ctx, t, rt, actor)
	if len(primary) > 0 && actor.Role != "admin" {
		role := fmt.Sprintf("panel-%d", actor.ID)
		seedRoleContext(ctx, t, rt.Store, role, primary...)
		pgBindContext(ctx, t, rt.Store, actor.ID, role)
	}
	return actor, session
}

func liveClusterTestRouter(t *testing.T, reg *kube.Registry, store *db.Store) *chi.Mux {
	t.Helper()
	if store == nil {
		store = newTestStore(t)
	}
	seedWorkloadIdentities(t, reg)
	rt := &access.Runtime{Registry: reg, Store: store}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		anonymous := auth.NewSessionStore(store).Authenticate(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			source := auth.UserFromContext(req.Context())
			if source == nil {
				anonymous.ServeHTTP(w, req)
				return
			}
			actor, session := fixturePrincipal(req.Context(), t, rt, source)
			session(next).ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), actor)))
		})
	}, rbac.MiddlewareWithServerAccess(rt, nil))
	return r
}

// Issuance fixtures use a persistent named browser session so the CSR
// subject and every credential recheck are tied to the same SQL account.
func clusterActionTestRouter(t *testing.T, k *kube.Client, enabled bool, external, username string) http.Handler {
	t.Helper()
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	identifyTestCSR(k)
	admin := workloadTestActor(t, rt.Store, username, "admin")
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	token, csrf, err := sessions.Create(t.Context(), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil))
	MountClusterActions(r, k, enabled, external)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		r.ServeHTTP(w, req)
	})
}
