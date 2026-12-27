package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func fileSession(t *testing.T, reg *kube.Registry, cluster string) func(http.Handler) http.Handler {
	t.Helper()
	grants := []sa.Grant{{Action: "server.view"}}
	for _, action := range strings.Fields("list read download stat write create upload rename mkdir delete archiveDownload") {
		grants = append(grants, sa.Grant{Action: "files." + action, Selectors: []sa.Selector{{Path: ".", Mode: "subtree"}}})
	}
	raw, err := json.Marshal(grants)
	if err != nil {
		t.Fatal(err)
	}
	_, authorize := logSession(t, reg, cluster, string(raw))
	return authorize
}

func filesTestRegistry(t *testing.T, k *kube.Client) *kube.Registry {
	t.Helper()
	for _, metadata := range []metav1.ObjectMeta{{Name: metav1.NamespaceSystem, UID: "registration"}, {Name: scope.DefaultNamespace, UID: "ns"}} {
		if _, err := k.Typed.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{ObjectMeta: metadata}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	return reg
}

// Capture a real admission for tests of lower-level operations. The handler
// returns before these tests drive their clocks, so detach its lifetime only.
func transferContext(t *testing.T, authorize func(http.Handler) http.Handler, path string) context.Context {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/alpha/"+path, nil)
	rec := httptest.NewRecorder()
	var ctx context.Context
	authorize(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctx = context.WithoutCancel(r.Context())
	})).ServeHTTP(rec, req)
	if ctx == nil || !StreamAuthorized(ctx) {
		t.Fatalf("no live authorization for %s: %d %s", path, rec.Code, rec.Body)
	}
	return ctx
}

func contentSession(t *testing.T) (*kube.Client, func(http.Handler) http.Handler) {
	t.Helper()
	_, _, k, reg := newGameRouteFixture(t, map[string]any{"capabilities": map[string]any{"mods": map[string]any{"path": "mods"}}}, "[]")
	_, authorize := logSession(t, reg, scope.DefaultCluster, `[{"action":"server.view"},{"action":"content.view"}]`)
	return k, authorize
}

func manifestContext(t *testing.T) context.Context {
	t.Helper()
	_, authorize := contentSession(t)
	return transferContext(t, authorize, "mods")
}

func TestStreamRequiresCurrentCallerAndBinding(t *testing.T) {
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	store, authorize := logSession(t, reg, scope.DefaultCluster, `[{"action":"server.view"},{"action":"logs.history"}]`)
	ctx := transferContext(t, authorize, "logs/history")
	b, _ := access.ServerFrom(ctx)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, invalid := range []context.Context{
		t.Context(), auth.WithUser(t.Context(), &auth.User{ID: 42}),
		access.WithBinding(t.Context(), b), access.WithRuntime(ctx, nil),
		access.WithBinding(ctx, access.Binding{}), auth.WithUser(ctx, &auth.User{ID: 43}), cancelled,
	} {
		if StreamAuthorized(invalid) {
			t.Fatal("accepted an incomplete, cancelled or mismatched caller")
		}
	}
	if err := auth.NewSessionStore(store).DeleteForUser(t.Context(), 42); err != nil {
		t.Fatal(err)
	}
	if StreamAuthorized(ctx) {
		t.Fatal("revoked session retained the transfer")
	}
}

func TestFileReadRevokedAtHandoff(t *testing.T) {
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	authorize := fileSession(t, reg, scope.DefaultCluster)
	ctx := transferContext(t, authorize, "files/read?path=/target")
	b, ok := rbac.BoundFilePolicy(ctx)
	if !ok || b.UID != "gs-uid" || !b.Allows("files.read", "target") {
		t.Fatalf("wrong file admission: %+v", b)
	}
	store := access.RuntimeFrom(ctx).Store
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM server_access_memberships WHERE user_id=42"); err != nil {
		t.Fatal(err)
	}
	if StreamAuthorized(ctx) {
		t.Fatal("removed file grant retained transfer access")
	}
}
