package handlers

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestCaptureDenialsAuditedBeforeResponseOnSelectedCluster(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	home, _ := reg.Get("local")
	ns := scope.DefaultNamespace
	obj := fleetObject("GameServer", ns, "home-only", "home-uid")
	if _, err := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	actor := &auth.User{ID: bindingTestAdmin(t, store), Username: "audited-admin"}
	var err error
	actor.Perms, err = auth.LoadPrimaryPerms(t.Context(), store.DB, actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	auditor := audit.New(store)
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), actor)))
		})
	})
	router.Use(audit.Middleware(auditor))
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, rbac.NewFileAccess(reg, reg), auditor))
	MountCapture(router, reg, auditor, CaptureConfig{}, "", "", "")
	for _, tc := range []struct{ cluster, id, reason string }{{"remote", "denied-remote", "server_not_found"}, {"local", "missing-local", "not_found"}} {
		res := rawBindingRequest(t, router, "GET", "/servers/home-only:capture-file?cluster="+tc.cluster+"&id="+tc.id, nil)
		if res.Code != 404 {
			t.Fatalf("%s: got %d %s", tc.cluster, res.Code, res.Body)
		}
		var count int
		if err := store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_events WHERE actor=? AND method='GET' AND target=? AND path='/servers/home-only:capture-file' AND reason=? AND status=404`, actor.Username, "home-only:"+tc.id, tc.reason).Scan(&count); err != nil || count != 1 {
			t.Fatalf("%s synchronous audit rows=%d err=%v", tc.cluster, count, err)
		}
	}
}
