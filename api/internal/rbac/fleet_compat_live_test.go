package rbac

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

type compatCredential struct {
	name, cookie, csrf, bearer string
}

func (c compatCredential) check(t *testing.T, handler http.Handler, row compatRoute, uid string, want int) {
	t.Helper()
	path := row.path
	if strings.Contains(path, "/files/") {
		path += "?path=world/file&expectedUID=" + uid
		if row.method == http.MethodPost && strings.HasSuffix(row.path, "/archive") {
			path += "&dest=world/archive.zip"
		}
	}
	req := httptest.NewRequestWithContext(t.Context(), row.method, path, nil)
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: c.cookie})
		req.Header.Set("X-Gameplane-CSRF", c.csrf)
	} else {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Errorf("%s %s %s: HTTP %d %s, want %d", c.name, row.method, path, rec.Code, rec.Body, want)
	}
	if reached := rec.Header().Get("X-Test-Handoff") == "true"; reached != (want == http.StatusNoContent) {
		t.Errorf("%s %s %s: handler reached=%v", c.name, row.method, path, reached)
	}
	if want == http.StatusGone {
		if link := rec.Header().Get("Link"); link != `</servers/srv/access/members?cluster=local&namespace=`+scope.DefaultNamespace+`>; rel="successor-version"` {
			t.Errorf("wrong successor link %q", link)
		}
	}
}

func compatRegistry(t *testing.T) *kube.Registry {
	t.Helper()
	reg := kube.NewRegistry(scope.DefaultCluster)
	k := &kube.Client{
		Typed: kubefake.NewClientset(
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "namespace"}},
		),
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	reg.Set(scope.DefaultCluster, k)
	server := faServer(scope.DefaultNamespace, "srv", 7, "8")
	server.SetAPIVersion("gameplane.local/v1alpha1")
	server.SetKind("GameServer")
	server.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}, "idle": map[string]any{"enabled": true}}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Create(t.Context(), server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	mods := map[string]any{"path": "mods", "registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth"}}}}
	template := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate",
		"metadata": map[string]any{"name": "game", "uid": "game-uid"},
		"spec":     map[string]any{"consoleMode": "rcon", "capabilities": map[string]any{"mods": mods}},
	}}
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), template, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return reg
}

// Revalidate through a derived request context as the stream/session
// watchers do. An identical user ID in another installation is unrelated.
func checkCompatHandoff(t *testing.T, r *http.Request, b access.Binding, other *access.Runtime) {
	t.Helper()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	id := b.Snapshot.UserID
	if b.Revalidate == nil || !b.Revalidate(ctx, id) {
		t.Fatalf("live %s handoff rejected", r.URL.Path)
	}
	logRoute := strings.HasPrefix(r.URL.Path, "/ws/servers/")
	if logRoute && LogClient(r) == nil {
		t.Fatal("live log route lost its workload client")
	}
	refuse := func(check context.Context, name string) {
		t.Helper()
		if logRoute && (LogClient(r.WithContext(check)) != nil || LogReplayAllowed(check) || SetupLogsAllowed(check)) {
			t.Fatalf("%s retained log permission in substituted context %s", r.URL.Path, name)
		}
		if b.Revalidate(check, id) {
			t.Fatalf("%s accepted substituted context %s", r.URL.Path, name)
		}
		if b.ReadCurrent != nil {
			if _, ok := b.ReadCurrent(check); ok {
				t.Fatalf("%s refreshed with substituted context %s", r.URL.Path, name)
			}
		}
	}
	refuse(access.WithRuntime(ctx, nil), "missing runtime")
	refuse(access.WithRuntime(ctx, other), "different installation")
	refuse(auth.WithUser(ctx, &auth.User{ID: id}), "different user context")
	if caller, ok := auth.SFTPCallerFromContext(ctx); ok {
		caller.SessionID++
		refuse(auth.WithSFTPCaller(ctx, caller), "different SFTP session")
	}
	if token, ok := auth.MCPTokenFromContext(ctx); ok {
		refuse(auth.WithMCPToken(ctx, token+1), "different MCP token")
	}
}

// Authenticate real SQL-backed credentials and dispatch every named target
// through the live UID middleware. The sentinel checks what a handler receives.
// The legacy collaborator annotation remains present throughout the run.
func TestFleetCompatibilityLiveServers(t *testing.T) {
	ctx, store, reg := t.Context(), migratedStore(t), compatRegistry(t)
	other := &access.Runtime{Registry: reg, Store: migratedStore(t)}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, WorkloadPermissionAllowed)
	browser := func(id int64, name, role string) compatCredential {
		t.Helper()
		for _, dbStore := range []*db.Store{store, other.Store} {
			if _, err := dbStore.DB.ExecContext(ctx, "INSERT INTO users(id,username,role) VALUES(?,?,?)", id, name, role); err != nil {
				t.Fatal(err)
			}
			if err := dbStore.SetClusterRoleBinding(ctx, nil, id, scope.DefaultCluster, role); err != nil {
				t.Fatal(err)
			}
		}
		cookie, csrf, err := sessions.Create(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return compatCredential{name: name, cookie: cookie, csrf: csrf}
	}
	owner := browser(7, "owner", "@assigned-servers-only")
	retired := browser(8, "retired", "@assigned-servers-only")
	operator := browser(9, "operator-user", RoleOperator)
	blocked := browser(10, "blocked", RoleOperator)
	admin := browser(11, "panel-admin", RoleAdmin)
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('blocked',10,'local','registration',?,'namespace','srv','srv-uid','server.view','[]')`, scope.DefaultNamespace); err != nil {
		t.Fatal(err)
	}
	mcp := func(id int64, name string) compatCredential {
		t.Helper()
		_, token, err := sessions.CreateMCPToken(ctx, id, name, 30)
		if err != nil {
			t.Fatal(err)
		}
		return compatCredential{name: name, bearer: token}
	}
	// Separate token budgets keep the 79 dispatches below each token's burst.
	mcpRead, mcpWrite := mcp(11, "admin-read"), mcp(11, "admin-write")
	blockedMCP := mcp(10, "blocked-read")
	service, _, err := sessions.CreateSFTPServiceToken(ctx, scope.DefaultCluster)
	if err != nil {
		t.Fatal(err)
	}
	sftp := func(id int64, name string) compatCredential {
		t.Helper()
		token, _, err := sessions.IssueSFTPSessionForToken(ctx, id, scope.DefaultCluster, "password", 0, service.ID)
		if err != nil {
			t.Fatal(err)
		}
		return compatCredential{name: name, bearer: token}
	}
	fileUser, blockedFileUser := sftp(9, "sftp"), sftp(10, "blocked-sftp")
	rt := &access.Runtime{Registry: reg, Store: store}
	var editOwner string
	var editRequest *http.Request
	sentinel := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := access.ServerFrom(r.Context())
		if !ok || b.Server.Target.UID != "srv-uid" || b.Server.Target.NamespaceUID != "namespace" ||
			b.Server.Target.RegistrationUID != "registration" || b.Snapshot.UserID != auth.UserFromContext(r.Context()).ID {
			t.Errorf("%s dispatched without a matching actor and target", r.URL.Path)
		}
		if r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/servers/srv", "/ws/servers/srv/logs", "/ws/servers/srv/logs/pod", "/servers/srv/files/list":
				checkCompatHandoff(t, r, b, other)
			}
		}
		if strings.Contains(r.URL.Path, "/files/") {
			if policy, bound := BoundFilePolicy(r.Context()); !bound || policy.UID != "srv-uid" {
				t.Errorf("%s dispatched without its file policy", r.URL.Path)
			} else if strings.HasSuffix(r.URL.Path, "/editopen") {
				editOwner = policy.EditOwner
				editRequest = r
				if _, err := policy.Encode(); err != nil || len(editOwner) != 64 {
					t.Errorf("invalid credential binding for edit session: %v", err)
				}
			} else if policy.EditOwner != "" {
				t.Errorf("%s included an unnecessary edit identity", r.URL.Path)
			}
		}
		w.Header().Set("X-Test-Handoff", "true")
		w.WriteHeader(http.StatusNoContent)
	})
	live := MiddlewareWithServerAccess(rt, NewFileAccess(reg, reg))(sentinel)
	handler := sessions.Authenticate(sessions.MCPTokenGuard(sessions.SFTPSessionGuard(live)))
	t.Run("scoped edit owner", func(t *testing.T) {
		open := compatRoute{method: http.MethodPost, path: "/servers/srv/files/editopen"}
		seen := map[string]bool{}
		for _, client := range []compatCredential{operator, fileUser, sftp(9, "another-sftp")} {
			editRequest = nil
			client.check(t, handler, open, "srv-uid", http.StatusNoContent)
			owner := editOwner
			client.check(t, handler, open, "srv-uid", http.StatusNoContent)
			if editRequest == nil || owner == "" || editOwner != owner || seen[owner] {
				t.Fatalf("edit owner was unstable or reused for %s", client.name)
			}
			seen[owner] = true
			binding, bound := access.ServerFrom(editRequest.Context())
			if !bound || binding.Revalidate == nil || !binding.Revalidate(editRequest.Context(), 9) || binding.Revalidate(editRequest.Context(), 10) {
				t.Fatalf("invalid edit handoff check for %s", client.name)
			}
			// A replacement transport can report all the same object UIDs.
			// Neither a browser nor SFTP can resume the old transfer with it.
			original := reg.Default()
			reg.Set(scope.DefaultCluster, &kube.Client{Typed: original.Typed, Dynamic: original.Dynamic})
			accepted := binding.Revalidate(editRequest.Context(), 9)
			reg.Set(scope.DefaultCluster, original)
			if accepted {
				t.Errorf("resumed %s edit on a replacement cluster client", client.name)
			}
		}
		fileUser.check(t, handler, open, "old-uid", http.StatusForbidden)
		blockedFileUser.check(t, handler, open, "srv-uid", http.StatusNotFound)
		mcpWrite.check(t, handler, open, "srv-uid", http.StatusForbidden)
	})
	named := 0
	for _, row := range loadCompatRoutes(t) {
		if !strings.HasPrefix(row.path, "/servers/srv") && !strings.HasPrefix(row.path, "/ws/servers/srv/") {
			continue
		}
		named++
		t.Run(row.method+row.path, func(t *testing.T) {
			if row.key == "servers:console" {
				templates := reg.Default().Dynamic.Resource(kube.GVRs["templates"])
				tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				setMode := func(mode string) {
					t.Helper()
					if err := unstructured.SetNestedField(tmpl.Object, mode, "spec", "consoleMode"); err != nil {
						t.Fatal(err)
					}
					if _, err := templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				expected, other := "rcon", "pty"
				if strings.HasSuffix(row.path, "/console-pty") {
					expected, other = other, expected
				}
				setMode(other)
				operator.check(t, handler, row, "srv-uid", http.StatusForbidden)
				setMode(expected)
			}
			for _, denied := range []compatCredential{retired, blocked} {
				denied.check(t, handler, row, "srv-uid", http.StatusNotFound)
			}
			// The frozen fleet table records the old outer gate. Spec 039
			// confines personal links to their owner even for panel admins.
			if strings.HasSuffix(row.path, ":shares") || strings.Contains(row.path, "/shares/") {
				operator.check(t, handler, row, "srv-uid", http.StatusForbidden)
				admin.check(t, handler, row, "srv-uid", http.StatusForbidden)
				owner.check(t, handler, row, "srv-uid", http.StatusNoContent)
			} else if row.condition == "owner" {
				operator.check(t, handler, row, "srv-uid", http.StatusForbidden)
				want := http.StatusNoContent
				if strings.HasSuffix(row.path, ":collaborators") {
					want = http.StatusGone
				}
				owner.check(t, handler, row, "srv-uid", want)
				admin.check(t, handler, row, "srv-uid", want)
			} else if row.key == "captures:manage" {
				operator.check(t, handler, row, "srv-uid", http.StatusForbidden)
			} else {
				operator.check(t, handler, row, "srv-uid", http.StatusNoContent)
			}
			switch {
			case row.condition == "mcp":
				mcpRead.check(t, handler, row, "srv-uid", http.StatusNoContent)
				blockedMCP.check(t, handler, row, "srv-uid", http.StatusNotFound)
			case row.method == http.MethodGet:
				mcpRead.check(t, handler, row, "srv-uid", http.StatusForbidden)
			default:
				mcpWrite.check(t, handler, row, "srv-uid", http.StatusForbidden)
			}
			if row.condition == "sftp" {
				fileUser.check(t, handler, row, "srv-uid", http.StatusNoContent)
				fileUser.check(t, handler, row, "old-uid", http.StatusForbidden)
				blockedFileUser.check(t, handler, row, "srv-uid", http.StatusNotFound)
			} else {
				fileUser.check(t, handler, row, "srv-uid", http.StatusForbidden)
			}
		})
	}
	if named != 79 {
		t.Fatalf("exercised %d named server routes, want 79", named)
	}
}
