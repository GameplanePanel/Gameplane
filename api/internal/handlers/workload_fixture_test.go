package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func bindingTestRegistry() *kube.Registry {
	registration := newCluster("remote", nil, nil)
	registration.SetUID("remote-generation")
	home := fakeKubeClient(registration)
	names := []runtime.Object{&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "local-generation"}}}
	for _, n := range scope.AllowedNamespaces {
		names = append(names, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: n, UID: types.UID("uid-" + n)}})
	}
	home.Typed = kubefake.NewClientset(names...)
	reg := clusterTestRegistry(home)
	workload := fakeKubeClient()
	workload.Typed = kubefake.NewClientset(names...)
	reg.SetWithUID("remote", "remote-generation", workload)
	return reg
}

func bindingTestRouter(t *testing.T, store *db.Store, actorID int64, reg *kube.Registry) (http.Handler, *auth.SessionStore) {
	t.Helper()
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			perms, err := sessions.LoadPerms(req.Context(), actorID)
			if err != nil {
				t.Errorf("load principal: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: actorID, Perms: perms})))
		})
	})
	r.Use(rbac.Middleware(reg))
	MountUsers(r, store, sessions, reg)
	MountRolesWithHelm(r, store, nil, reg)
	return r, sessions
}

func bindingTestAdmin(t *testing.T, store *db.Store) int64 {
	t.Helper()
	id := seedUser(t, store, "workload-test-admin", "admin", "")
	if err := store.SetClusterRoleBinding(t.Context(), nil, id, scope.DefaultCluster, "admin"); err != nil {
		t.Fatal(err)
	}
	return id
}

func newBindingTestServer(t *testing.T) (*httptest.Server, *db.Store, *auth.SessionStore) {
	t.Helper()
	store := newTestStore(t)
	router, sessions := bindingTestRouter(t, store, bindingTestAdmin(t, store), bindingTestRegistry())
	seedRole(t, store, "workload-reader", "servers:read")
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return server, store, sessions
}

// Exercise the same two requests as an API client. Failed previews still lead
// to a direct attempt so the tests prove the guard on the mutation itself.
func withBindingPreview(method, path string, body any, send func(string, any) (int, []byte)) (string, any) {
	u, err := url.Parse(path)
	if err != nil {
		return path, body
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 3 || parts[0] != "users" || parts[2] != "bindings" {
		return path, body
	}
	var grant addBindingReq
	if method == http.MethodPost && len(parts) == 3 {
		raw, err := json.Marshal(body)
		if err != nil || json.Unmarshal(raw, &grant) != nil {
			return path, body
		}
	} else if method == http.MethodDelete && len(parts) == 5 {
		grant = addBindingReq{Operation: "revoke", RoleName: parts[3], Namespace: parts[4], Cluster: u.Query().Get("cluster")}
	} else {
		return path, body
	}
	preview := *u
	preview.Path = "/" + strings.Join(parts[:3], "/") + "/preview"
	preview.RawQuery = ""
	status, raw := send(preview.String(), grant)
	if status != http.StatusOK {
		return path, body
	}
	var result bindingChange
	if json.Unmarshal(raw, &result) != nil || result.Preview == "" {
		return path, body
	}
	if method == http.MethodDelete {
		q := u.Query()
		q.Set("preview", result.Preview)
		u.RawQuery = q.Encode()
		return u.String(), body
	}
	grant.Preview = result.Preview
	return path, grant
}

func doBindingReq(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	path, body = withBindingPreview(method, path, body, func(p string, b any) (int, []byte) { return doReq(t, http.MethodPost, p, b) })
	return doReq(t, method, path, body)
}
