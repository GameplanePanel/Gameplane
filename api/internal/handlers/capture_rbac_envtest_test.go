//go:build envtest

package handlers

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/db/dbtest"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Exercise the real dispatcher against envtest with one stored account and
// one authenticated browser session per role. No login rate limit is involved.
func mountCaptureEnvRoutes(r chi.Router, reg *kube.Registry, store *db.Store, auditor *audit.Auditor, role string) (int64, error) {
	ctx := context.Background()
	var id int64
	if err := store.DB.QueryRowContext(ctx, "INSERT INTO users(username,role) VALUES(?,?) RETURNING id", uniqueResourceName("capture-user"), role).Scan(&id); err != nil {
		return 0, err
	}
	if err := store.SetClusterRoleBinding(ctx, nil, id, scope.DefaultCluster, role); err != nil {
		return 0, err
	}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	token, csrf, err := sessions.Create(ctx, id)
	if err != nil {
		return 0, err
	}
	session := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			req.Header.Set("X-Gameplane-CSRF", csrf)
			next.ServeHTTP(w, req)
		})
	}
	rt := &access.Runtime{Store: store, Registry: reg}
	router := r.With(session, sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil, auditor))
	MountCapture(router, reg, auditor, CaptureConfig{
		FeatureEnabled: true, DefaultRetentionSeconds: 86400, MaxRetentionSeconds: 604800,
		DefaultMaxDurationSecs: 300, DefaultMaxSizeBytes: 943718400,
	}, "", "", "")
	return id, nil
}

func newCaptureRBACRouter(t *testing.T, role string) (*chi.Mux, int64) {
	t.Helper()
	r := chi.NewRouter()
	store := newTestStore(t)
	id, err := mountCaptureEnvRoutes(r, clusterTestRegistry(kubeC), store, audit.New(store), role)
	if err != nil {
		t.Fatal(err)
	}
	return r, id
}

// createRBACTestServer writes a bare GameServer fixture (capture
// disabled) for the RBAC matrix; the 403/401 checks never reach the
// handler at all, and the "admin is reachable" checks only need
// downstream 400/404/409 to be acceptable, not a fully-provisioned
// capture-ready server.
func createRBACTestServer(t *testing.T, name string, ownerID int64) {
	t.Helper()
	metadata := map[string]any{"name": name, "namespace": scope.DefaultNamespace}
	if ownerID != 0 {
		metadata["annotations"] = map[string]any{
			"gameplane.local/owner-id": strconv.FormatInt(ownerID, 10),
		}
	}
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   metadata,
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
		},
	}}
	if _, err := kubeC.Dynamic.Resource(gvrServers()).
		Namespace(scope.DefaultNamespace).
		Create(context.Background(), gs, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create server fixture %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = kubeC.Dynamic.Resource(gvrServers()).
			Namespace(scope.DefaultNamespace).
			Delete(context.Background(), name, metav1.DeleteOptions{})
	})
}

// adminUser is used by the security settings envtest fixtures.
func adminUser() *auth.User {
	return &auth.User{
		ID:       1,
		Username: "admin-rbac",
		Role:     rbac.RoleAdmin,
		Perms: map[string]map[string]map[string]struct{}{
			"*": {"*": {"*": {}}},
		},
	}
}

func checkCaptureRole(t *testing.T, role string, owner bool) {
	t.Helper()
	r, id := newCaptureRBACRouter(t, role)
	if !owner {
		id = 0
	}
	server := uniqueResourceName("capture-rbac")
	createRBACTestServer(t, server, id)
	for _, route := range captureRBACRoutes() {
		t.Run(route.label, func(t *testing.T) {
			rr := do(t, r, route.method, "/servers/"+server+route.suffix, route.body)
			want := http.StatusForbidden
			if role == rbac.RoleAdmin {
				want = route.adminStatus
			}
			if rr.Code != want {
				t.Errorf("%s %s %s = %d, want %d: %s", role, route.method, route.suffix, rr.Code, want, rr.Body)
			}
		})
	}
}

func TestCaptureRBAC_OperatorMatrix_403(t *testing.T) {
	checkCaptureRole(t, rbac.RoleOperator, false)
}

func TestCaptureRBAC_ViewerMatrix_Denied(t *testing.T) {
	checkCaptureRole(t, rbac.RoleViewer, false)
}

func TestCaptureRBAC_AdminMatrix_Reachable(t *testing.T) {
	checkCaptureRole(t, rbac.RoleAdmin, false)
}

func TestCaptureRBAC_OwnerWithoutCapturesManage_403(t *testing.T) {
	checkCaptureRole(t, assignedServersOnly, true)
}

// newBrokenAuditStore opens a normal in-memory sqlite store, runs
// migrations (so it starts out schema-valid, not merely absent), then
// closes it — every subsequent Exec/Query on the underlying *sql.DB
// deterministically returns sql.ErrConnDone-derived errors, giving
// audit.Auditor.WriteSync a clean, reproducible failure without needing
// to point it at an unwritable filesystem path. Uses its own uniquely
// named DSN (not the unnamed "file::memory:" newTestStore uses, and not
// captureAuditStore's "captureaudit" name) so closing it can't pin or
// interfere with any other test's shared in-memory database — see
// suite_envtest_test.go's TestMain comment on why DSN names must be
// distinct here.
func newBrokenAuditStore(t *testing.T) *db.Store {
	t.Helper()
	store := dbtest.Open(t.Context(), t, "file:capturebroken?mode=memory&cache=shared&_pragma=journal_mode(WAL)")
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	return store
}

func TestCaptureAudit_BrokenStore_FailsOperation(t *testing.T) {
	r := chi.NewRouter()
	if _, err := mountCaptureEnvRoutes(r, clusterTestRegistry(kubeC), newTestStore(t), audit.New(newBrokenAuditStore(t)), rbac.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	server := uniqueResourceName("capture-audit")
	createRBACTestServer(t, server, 0)
	problem := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.Header.Set("Accept", "application/problem+json")
		r.ServeHTTP(w, req)
	})
	const masked = "Internal Server Error\n"
	const maskedProblem = `{"type":"about:blank","status":500,"title":"Internal Server Error","detail":"Internal Server Error","messageId":"server.generic.500","args":{}}` + "\n"
	// The disabled server reaches the start handler, the missing capture
	// reaches delete, and download is denied by the UID-pinning middleware.
	// Both layers must mask the audit failure without appending any data.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, ":capture-start", captureStartReq{MaxDurationSeconds: 60, MaxSizeBytes: 1024}},
		{http.MethodDelete, ":capture?id=cap-ghost", nil},
		{http.MethodGet, ":capture-file?id=cap-ghost", nil},
	} {
		path := "/servers/" + server + tc.path
		rr := do(t, r, tc.method, path, tc.body)
		if rr.Code != http.StatusInternalServerError || rr.Body.String() != masked {
			t.Errorf("%s %s: expected a masked 500, got %d %q", tc.method, tc.path, rr.Code, rr.Body.String())
		}
		rr = do(t, problem, tc.method, path, tc.body)
		if rr.Code != http.StatusInternalServerError || rr.Header().Get("Content-Type") != "application/problem+json" || rr.Body.String() != maskedProblem {
			t.Errorf("%s %s: expected a masked problem document, got %d %q", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}
	captures, err := kubeC.ListNetworkCaptures(t.Context(), scope.DefaultNamespace, server)
	if err != nil || len(captures) != 0 {
		t.Fatalf("unexpected capture side effect: %v %v", captures, err)
	}
}
