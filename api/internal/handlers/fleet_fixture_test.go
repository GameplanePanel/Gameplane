package handlers

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

// Give each workload real registration and namespace identities. Populate
// the trackers directly so request-count assertions exclude setup traffic.
func seedWorkloadIdentities(t *testing.T, reg *kube.Registry) {
	t.Helper()
	for _, id := range reg.IDs() {
		k, _ := reg.Get(id)
		if k == nil || k.Typed == nil {
			continue
		}
		if typed, ok := k.Typed.(*kubefake.Clientset); ok {
			tracker := typed.Tracker()
			for _, name := range append([]string{metav1.NamespaceSystem}, scope.AllowedNamespaces...) {
				uid := "uid-" + name
				if name == metav1.NamespaceSystem {
					uid = id + "-generation"
				}
				row := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}
				if err := tracker.Add(row); err != nil && !apierrors.IsAlreadyExists(err) {
					t.Fatal(err)
				}
			}
		}
		if id == reg.DefaultID() || reg.Management() == nil || reg.Management().IsStandalone() {
			continue
		}
		if reg.Management().Dynamic == nil {
			reg.Management().Dynamic = fakeKubeClient().Dynamic
		}
		home := reg.Management().Dynamic.(*dynamicfake.FakeDynamicClient).Tracker()
		raw, err := home.Get(kube.GVRCluster, "", id)
		row := newCluster(id, nil, nil)
		switch {
		case err == nil:
			row = raw.(*unstructured.Unstructured)
		case !apierrors.IsNotFound(err):
			t.Fatal(err)
		}
		row.SetUID(types.UID(id + "-generation"))
		if err == nil {
			err = home.Update(kube.GVRCluster, row, "")
		} else {
			err = home.Create(kube.GVRCluster, row, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		reg.SetWithUID(id, row.GetUID(), k)
	}
}

func fleetTestRuntime(t *testing.T, reg *kube.Registry) *access.Runtime {
	t.Helper()
	seedWorkloadIdentities(t, reg)
	return &access.Runtime{Registry: reg, Store: newTestStore(t)}
}

// The requested keys describe SQL fixtures. The authenticated principal is
// loaded from its session and the current database and workload identities.
func seedFleetActor(t *testing.T, rt *access.Runtime, user *auth.User) {
	t.Helper()
	seedFleetActorContext(t.Context(), t, rt, user)
}

func seedFleetActorContext(ctx context.Context, t *testing.T, rt *access.Runtime, user *auth.User) {
	t.Helper()
	name := fmt.Sprintf("reader-%d", user.ID)
	role := assignedServersOnly
	if user.Role == "admin" {
		role = "admin"
	}
	// A registration fixture can also insert unrelated users between
	// requests. Let the database allocate those actors' IDs too.
	if user.ID == 0 {
		if user.Username == "" {
			t.Fatal("an automatically numbered fixture user needs a username")
		}
		err := rt.Store.DB.QueryRowContext(ctx, "INSERT INTO users (username,role) VALUES(?,?) RETURNING id", user.Username, role).Scan(&user.ID)
		if err != nil || user.ID <= 0 {
			t.Fatalf("allocate user ID on %s: id=%d, err=%v", rt.Store.Driver, user.ID, err)
		}
		name = user.Username
	} else if _, err := rt.Store.DB.ExecContext(ctx, "INSERT INTO users (id,username,role) VALUES(?,?,?)", user.ID, name, role); err != nil {
		t.Fatal(err)
	}
	pgBindContext(ctx, t, rt.Store, user.ID, role)
	if role == "admin" {
		return
	}
	index := 0
	for cl, namespaces := range user.Perms {
		for ns, perms := range namespaces {
			index++
			role := fmt.Sprintf("%s-%d", name, index)
			keys := make([]string, 0, len(perms))
			for key := range perms {
				keys = append(keys, key)
			}
			seedRoleContext(ctx, t, rt.Store, role, keys...)
			nsUID := ""
			if ns != "*" {
				nsUID = "uid-" + ns
			}
			if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
				VALUES(?,?,?,?,'workload',?,?)`, user.ID, role, cl, ns, cl+"-generation", nsUID); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func fleetRouter(t *testing.T, reg *kube.Registry, actors ...*auth.User) http.Handler {
	t.Helper()
	return fleetTestRoutes(t, fleetTestRuntime(t, reg), actors...)
}

func fleetTestRoutes(t *testing.T, rt *access.Runtime, actors ...*auth.User) http.Handler {
	t.Helper()
	r := chi.NewRouter()
	r.Use(fleetSession(t, rt, actors...), rbac.MiddlewareWithServerAccess(rt, nil))
	MountFleet(r, rt.Registry, rt.Store)
	MountOwnership(r, rt.Registry, rt.Store)
	MountResources(r, rt.Registry, rt.Store)
	MountLifecycle(r, rt.Registry)
	MountTunnelCredentials(r, rt.Registry)
	return r
}

// fleetSession resolves the supplied fixture identity through a real SQL
// session, including current bindings and workload permission restrictions.
func fleetSession(t *testing.T, rt *access.Runtime, actors ...*auth.User) func(http.Handler) http.Handler {
	t.Helper()
	return fleetSessionContext(t.Context(), t, rt, actors...)
}

func fleetSessionContext(ctx context.Context, t *testing.T, rt *access.Runtime, actors ...*auth.User) func(http.Handler) http.Handler {
	t.Helper()
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	type credential struct{ token, csrf string }
	cookies := map[int64]credential{}
	for _, actor := range actors {
		seedFleetActorContext(ctx, t, rt, actor)
		token, csrf, err := sessions.Create(ctx, actor.ID)
		if err != nil {
			t.Fatal(err)
		}
		cookies[actor.ID] = credential{token, csrf}
	}
	return func(next http.Handler) http.Handler {
		handler := sessions.Authenticate(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if actor := auth.UserFromContext(req.Context()); actor != nil {
				session := cookies[actor.ID]
				req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: session.token})
				req.Header.Set("X-Gameplane-CSRF", session.csrf)
			}
			handler.ServeHTTP(w, req)
		})
	}
}
