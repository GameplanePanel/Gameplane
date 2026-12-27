package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestContentInstallRechecksSelectedActionAndProvider(t *testing.T) {
	for _, action := range []string{"content.install", "content.update", "content.installUrl"} {
		t.Run(action, func(t *testing.T) {
			const ns = scope.DefaultNamespace
			ctx := t.Context()
			store, reg := newTestStore(t), bindingTestRegistry()
			k, _ := reg.Get(scope.DefaultCluster)
			server := fleetObject("GameServer", ns, "alpha", "server-uid")
			server.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}, "version": "1"}
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			templates := k.Dynamic.Resource(kube.GVRs["templates"])
			template := fleetObject("GameTemplate", "", "game", "template-uid")
			template.Object["spec"] = map[string]any{"capabilities": map[string]any{"mods": map[string]any{
				"path": "mods", "registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth"}}},
				"install": map[string]any{"allowedHosts": []any{"approved.test"}},
			}}}
			template, err := templates.Create(ctx, template, metav1.CreateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			seedRole(t, store, "content-reader")
			id := seedUser(t, store, "installer", "content-reader", "")
			pgBind(t, store, id, "content-reader")
			const grants = `[{"action":"server.view"},{"action":"content.view"},{"action":"content.browse"},{"action":"content.install"},{"action":"content.update"},{"action":"content.installUrl"}]`
			if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
				VALUES(?,'local',?,'alpha','local-generation',?,'server-uid',?)`, id, ns, "uid-"+ns, grants); err != nil {
				t.Fatal(err)
			}
			sessions := auth.NewSessionStore(store)
			cookie, csrf, err := sessions.Create(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			check := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := r.Context()
				valid := rbac.StreamGrantValidator(reg)
				if !valid(ctx, id) || rbac.BindContentIntent(ctx, "content.remove") ||
					!rbac.BindContentIntent(ctx, action) || rbac.BindContentIntent(ctx, "content.install") || !valid(ctx, id) {
					t.Fatalf("could not bind exactly one %s operation", action)
				}
				if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
					VALUES('install-block',?,'local','local-generation',?,?,'alpha','server-uid',?,'[]')`, id, ns, "uid-"+ns, action); err != nil {
					t.Fatal(err)
				}
				if valid(ctx, id) {
					t.Fatal("selected operation remained authorized after a Block")
				}
				if _, err := store.DB.ExecContext(ctx, "DELETE FROM access_blocks WHERE id='install-block'"); err != nil {
					t.Fatal(err)
				}
				if !valid(ctx, id) {
					t.Fatal("initial content authority was not restored")
				}
				if err := unstructured.SetNestedSlice(template.Object, []any{map[string]any{"provider": "curseforge"}}, "spec", "capabilities", "mods", "registry", "providers"); err != nil {
					t.Fatal(err)
				}
				if _, err := templates.Update(ctx, template, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				if valid(ctx, id) {
					t.Fatal("provider policy changed during install")
				}
				w.WriteHeader(http.StatusNoContent)
			})
			handler := sessions.Authenticate(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil)(check))
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/alpha/mods/install", nil)
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
			req.Header.Set("X-Gameplane-CSRF", csrf)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent {
				t.Fatalf("install returned %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestBoundDownloadRechecksActorAndCaptureIdentity(t *testing.T) {
	const ns = scope.DefaultNamespace
	ctx := t.Context()
	store := newTestStore(t)
	reg := bindingTestRegistry()
	k, _ := reg.Get(scope.DefaultCluster)
	server := fleetObject("GameServer", ns, "alpha", "server-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	backup := newBackupFixture("archive", "Succeeded", "")
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: "server-uid"})
	backups := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns)
	if _, err := backups.Create(ctx, backup, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	captures := k.Dynamic.Resource(kube.GVRNetworkCapture).Namespace(ns)
	nc := newCompletedNetworkCapture(t, "capture", "alpha", time.Minute, 3600)
	nc.SetUID("first")
	nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: "server"})
	nc.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: server.GetAPIVersion(), Kind: "GameServer", Name: server.GetName(), UID: server.GetUID()}})
	if _, err := captures.Create(ctx, nc, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	user := bindingTestAdmin(t, store)
	other := seedUser(t, store, "other-admin", "admin", "other-admin-password")
	pgBind(t, store, other, "admin")
	sessions := auth.NewSessionStore(store)
	cookie, csrf, err := sessions.Create(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	// Even a replacement presenting identical objects must not receive the
	// in-flight operation authorized through a different client.
	replacementClient := &kube.Client{Typed: k.Typed, Dynamic: k.Dynamic}
	var replaceOn string
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "*", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if a.GetResource().Resource == replaceOn {
			reg.Set(scope.DefaultCluster, replacementClient)
			replaceOn = ""
		}
		return false, nil, nil
	})
	check := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		valid := rbac.StreamGrantValidator(reg)
		if !auth.RevalidateStreamSession(ctx) || !valid(ctx, user) || valid(ctx, other) {
			t.Fatal("download was not pinned to the authenticated user")
		}
		replaced := access.WithRuntime(ctx, &access.Runtime{Store: store, Registry: reg})
		if valid(access.WithRuntime(ctx, nil), user) || valid(replaced, user) || valid(auth.WithUser(ctx, &auth.User{ID: user}), user) {
			t.Fatal("download retained a substituted runtime or principal")
		}
		reg.Set(scope.DefaultCluster, replacementClient)
		if valid(ctx, user) {
			t.Fatal("transfer retained another client's authorization")
		}
		reg.Set(scope.DefaultCluster, k)
		if !valid(ctx, user) {
			t.Fatal("original client was refused")
		}
		if strings.HasSuffix(r.URL.Path, ":download") {
			now := metav1.Now()
			backup.SetDeletionTimestamp(&now)
			if _, err := backups.Update(ctx, backup, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if valid(ctx, user) {
				t.Fatal("deleting backup remained authorized")
			}
		}
		if strings.HasSuffix(r.URL.Path, ":capture-file") {
			if err := captures.Delete(ctx, nc.GetName(), metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			if valid(ctx, user) {
				t.Fatal("deleted capture remained authorized")
			}
			nc.SetUID("replacement")
			if _, err := captures.Create(ctx, nc, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			replacement, err := k.GetNetworkCapture(ctx, ns, nc.GetName())
			if err != nil || replacement == nil || replacement.UID != "replacement" {
				t.Fatalf("missing replacement capture: %+v %v", replacement, err)
			}
			if valid(ctx, user) || permittedCapture(ctx, replacement) {
				t.Fatal("replacement capture authorized at handoff or revalidation")
			}
			// A new credential check also rejects a changed fleet permission.
			pgBindContext(ctx, t, store, user, "viewer")
			if auth.RevalidateStreamSession(ctx) {
				t.Fatal("revoked download authority remained active")
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	stream := sessions.RevalidateStreams(func(*http.Request) bool { return true }, time.Minute, rbac.StreamGrantValidator(reg))
	rbacHandler := rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil)
	handler := sessions.Authenticate(rbacHandler(stream(check)))
	call := func(method, path string, want int) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s returned %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
	const download = "/backups/archive:download"
	const capture = "/servers/alpha:capture-file?id=capture"
	for _, unavailable := range []*kube.Client{nil, {Typed: k.Typed}} {
		reg.Set(scope.DefaultCluster, unavailable)
		call("GET", download, http.StatusNotFound)
		call("GET", capture, http.StatusNotFound)
	}
	reg.Set(scope.DefaultCluster, k)
	for path, resource := range map[string]string{capture: kube.GVRNetworkCapture.Resource, download: kube.GVRs["backups"].Resource} {
		replaceOn = resource
		call("GET", path, http.StatusNotFound)
		if replaceOn != "" {
			t.Fatalf("replacement during %s lookup never occurred", resource)
		}
		reg.Set(scope.DefaultCluster, k)
	}
	for _, query := range []string{"", "server=", "server=alpha&ser%76er=other", "server=alpha&Server=other", "server=bad.name"} {
		call("POST", "/restores:upload?"+query, http.StatusBadRequest)
	}
	call("POST", "/restores:upload?server=unknown", http.StatusNotFound)
	call("POST", "/restores:upload?server=alpha", http.StatusNoContent)
	call("GET", download, http.StatusNoContent)
	call("GET", download, http.StatusNotFound)
	call("GET", capture+"&id=other", http.StatusNotFound)
	call("GET", capture, http.StatusNoContent)
}

// Exercise a real panel session, migration, SQL decisions, middleware, chi
// handlers and Kubernetes mutations in one fixture covering Alex's namespace.
func TestServerAccessAlexHTTP(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(ctx, "sqlite", filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES ('assigned-only')")
	exec("INSERT INTO users(id,username,role) VALUES(39,'alex','assigned-only')")
	ns := scope.DefaultNamespace
	obj := func(name string) *unstructured.Unstructured {
		o := fleetObject("GameServer", ns, name, "uid-"+name)
		o.SetResourceVersion("15")
		o.SetAnnotations(map[string]string{"gameplane.local/collaborators": "39"})
		o.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}, "networking": map[string]any{"hostname": "old"}}
		o.Object["status"] = map[string]any{"phase": "Running", "secret": "hidden-field"}
		return o
	}
	k := fleetTestClient(obj("survival"), obj("staging"), obj("production"))
	for name, uid := range map[string]string{ns: "ns-live", metav1.NamespaceSystem: "cluster-live"} {
		if _, err := k.Typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	reg := kube.NewRegistry("local")
	reg.Set("local", k)
	grants := `[{"action":"server.view"},{"action":"settings.networking.view","selectors":[{"field":"hostname"}]},{"action":"settings.networking.edit","selectors":[{"field":"hostname"}]}]`
	for name, raw := range map[string]string{"survival": "[]", "staging": grants} {
		exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
			VALUES(39,'local',?,?,'cluster-live','ns-live',?,?)`, ns, name, "uid-"+name, raw)
	}
	exec(`INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES(39,'cluster-live','ns-live','uid-survival','power-user')`)
	sessions := auth.NewSessionStore(store)
	token, csrf, err := sessions.Create(ctx, 39)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(sessions.Authenticate)
	r.Use(audit.Middleware(audit.New(store)))
	r.Use(sessions.MCPTokenGuard)
	r.Use(sessions.SFTPSessionGuard)
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, rbac.NewFileAccess(reg, reg)))
	r.Use(sessions.RevalidateStreams(func(req *http.Request) bool { return strings.HasPrefix(req.URL.Path, "/ws/") }, 2500*time.Millisecond, rbac.StreamGrantValidator(reg)))
	closed := make(chan struct{})
	r.Get("/ws/servers/{name}/logs", func(w http.ResponseWriter, req *http.Request) {
		conn, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow(); close(closed) }()
		<-req.Context().Done()
	})
	MountResources(r, reg, store)
	MountServerSettings(r, reg, nil)
	MountLifecycle(r, reg)
	MountFleet(r, reg, store)
	MountCapture(r, reg, audit.New(store), CaptureConfig{FeatureEnabled: true}, "", "", "")
	MountServerCapabilities(r, reg, nil, CaptureConfig{FeatureEnabled: true})
	MountNamespaces(r, reg)
	MountOwnership(r, reg, store)
	call := func(method, path, body string, want int, expectedUID ...string) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		for _, id := range expectedUID {
			req.Header.Add("X-Gameplane-Server-UID", id)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s (want %d)", method, path, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	call("POST", "/servers/survival:restart", "", 409, "previous-uid")
	call("POST", "/servers/production:restart", "", 404, "previous-uid")
	call("GET", "/ws/servers/survival/logs?expectedUID=previous-uid", "", http.StatusConflict)
	call("GET", "/ws/servers/survival/logs?expectedUID=uid-survival&expectedUID=uid-survival", "", http.StatusConflict)
	if got, err := k.GetServer(ctx, ns, "survival"); err != nil || got.GetAnnotations()[restartRequestedAnnotation] != "" {
		t.Fatalf("stale dashboard restart changed the server: %v", err)
	}
	call("GET", "/servers/survival/settings/networking", "", http.StatusNotFound, "uid-survival")
	call("PUT", "/servers/survival/settings/networking", `{"uid":"uid-survival","resourceVersion":"15","fields":{"hostname":"unauthorized.example.test"}}`, http.StatusForbidden, "uid-survival")
	if saved, err := k.GetServer(ctx, ns, "survival"); err != nil {
		t.Fatal(err)
	} else if hostname, _, err := unstructured.NestedString(saved.Object, "spec", "networking", "hostname"); err != nil || hostname != "old" {
		t.Fatalf("Power User changed Survival networking: hostname=%q err=%v", hostname, err)
	}
	call("POST", "/servers/survival:restart", "", 202, "uid-survival")
	call("GET", "/servers/survival/capabilities", "", 200)
	call("GET", "/servers/production/capabilities", "", 404)
	call("PUT", "/servers/production:collaborators", `{"userIds":[39]}`, http.StatusNotFound)
	call("PUT", "/servers/missing:collaborators", `{"userIds":[39]}`, http.StatusNotFound)
	call("PUT", "/servers/staging:collaborators", `{"userIds":[39]}`, http.StatusForbidden)
	call("GET", "/servers/production/activity", "", http.StatusNotFound)
	controls := call("GET", "/servers/staging/access", "", 200)
	if !strings.Contains(controls, `"settings.networking.view"`) || strings.Contains(controls, `"power.restart"`) || strings.Contains(controls, `"fullSettings":true`) {
		t.Fatalf("wrong dashboard controls for Staging: %s", controls)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, 39, "local", "assigned-only"); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO role_permissions(role_name, permission) VALUES ('assigned-only','captures:server:read')")
	controller := true
	set := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "staging", Namespace: ns, UID: "uid-staging-set",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "staging", UID: "uid-staging", Controller: &controller}}}}
	if _, err := k.Typed.AppsV1().StatefulSets(ns).Create(ctx, set, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "staging-0", Namespace: ns, UID: "uid-staging-pod",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: set.Name, UID: set.UID, Controller: &controller}}}}
	if _, err := k.Typed.CoreV1().Pods(ns).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ name, backend, owner string }{
		{"server-cap", "server", "uid-staging"}, {"node-cap", "node", "uid-staging"}, {"old-cap", "server", "old-uid"},
	} {
		nc := newCompletedNetworkCapture(t, item.name, "staging", time.Minute, 3600)
		nc.SetUID(types.UID(item.name))
		nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: item.backend})
		nc.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "staging", UID: types.UID(item.owner)}})
		if err := unstructured.SetNestedField(nc.Object, "host 192.0.2.39", "spec", "filter"); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Dynamic.Resource(kube.GVRNetworkCapture).Namespace(ns).Create(ctx, nc, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	var projectedCapture struct{ Capture captureControls }
	if data := call("GET", "/servers/staging/access", "", 200); json.Unmarshal([]byte(data), &projectedCapture) != nil || !projectedCapture.Capture.Read || projectedCapture.Capture.Enabled == nil || projectedCapture.Capture.Enable || projectedCapture.Capture.Start {
		t.Fatalf("capture metadata reader controls: %s", data)
	}
	history := call("GET", "/servers/staging:captures", "", 200)
	var captures captureListResp
	if json.Unmarshal([]byte(history), &captures) != nil || captures.Total != 1 || len(captures.Captures) != 1 || captures.Captures[0].CaptureID != "server-cap" || captures.Captures[0].Controls == nil || *captures.Captures[0].Controls != (captureItemControls{}) || strings.Contains(history, "192.0.2.39") {
		t.Fatalf("capture history disagreed with read-only controls: %s", history)
	}
	call("GET", "/servers/staging:capture-file?id=server-cap", "", 403)
	call("GET", "/servers/staging:capture?id=node-cap", "", 404)
	exec("INSERT INTO role_permissions(role_name, permission) VALUES ('assigned-only','captures:server:delete')")
	history = call("GET", "/servers/staging:captures", "", 200)
	if json.Unmarshal([]byte(history), &captures) != nil || len(captures.Captures) != 1 || captures.Captures[0].Controls == nil || *captures.Captures[0].Controls != (captureItemControls{Delete: true}) {
		t.Fatalf("independent delete control not refreshed: %s", history)
	}
	call("DELETE", "/servers/staging:capture?id=node-cap", "", 404)
	call("DELETE", "/servers/staging:capture?id=old-cap", "", 404)
	call("DELETE", "/servers/staging:capture?id=server-cap", "", 200)
	call("GET", "/servers/survival/activity", "", 403)
	exec("DELETE FROM server_access_member_roles WHERE user_id=39 AND server_uid='uid-survival'")
	exec("UPDATE server_access_memberships SET grants=? WHERE server_name='survival'", `[{"action":"activity.view"},{"action":"server.view"}]`)
	activity := call("GET", "/servers/survival/activity", "", 200)
	if !strings.Contains(activity, "power.restart") || !strings.Contains(activity, "alex") || strings.Contains(activity, "/servers/") {
		t.Fatalf("redacted UID history: %s", activity)
	}
	// A stale attribution carrying the right UID but another name must
	// neither leak into this feed nor consume one of the page slots.
	tx, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	attribution := audit.Attribution{Scope: scope.WorkloadIdentity{Cluster: "local", RegistrationUID: "cluster-live", Namespace: ns, NamespaceUID: "ns-live"},
		Operation: "power.stop", Subject: "production", ServerUID: "uid-survival"}
	if err := audit.New(store).CommitReceipt(ctx, tx, audit.Event{Actor: "other", Method: "POST", Path: "/servers/production:stop", Status: 202}, attribution); err != nil {
		t.Fatal(err)
	}
	page := call("GET", "/servers/survival/activity?limit=1", "", http.StatusOK)
	var entries []serverActivityItem
	if err := json.Unmarshal([]byte(page), &entries); err != nil || len(entries) != 1 || entries[0].ID <= 0 || entries[0].Actor != "alex" || entries[0].Operation != "power.restart" || entries[0].Status != http.StatusAccepted {
		t.Fatalf("misattributed server activity: %s (%v)", page, err)
	}
	if older := call("GET", "/servers/survival/activity?before="+strconv.FormatInt(entries[0].ID, 10), "", http.StatusOK); strings.TrimSpace(older) != "[]" {
		t.Fatalf("before cursor included unverified or repeated activity: %s", older)
	}
	exec("UPDATE server_access_memberships SET grants=? WHERE server_name='staging'", `[{"action":"activity.view"},{"action":"server.view"}]`)
	if data := call("GET", "/servers/staging/activity", "", 200); strings.Contains(data, "power.restart") {
		t.Fatal("sibling activity exposed")
	}
	exec("UPDATE server_access_memberships SET grants=? WHERE server_name='staging'", grants)
	exec("UPDATE server_access_memberships SET grants='[]' WHERE server_name='survival'")
	exec("INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES(39,'cluster-live','ns-live','uid-survival','power-user')")
	live, err := k.GetServer(ctx, ns, "survival")
	if err != nil || live.GetAnnotations()[restartRequestedAnnotation] == "" {
		t.Fatalf("restart not persisted: %v", err)
	}
	call("POST", "/servers/staging:restart", "", 403)
	call("GET", "/servers/production", "", 404)
	call("POST", "/servers/production:restart", "", 404)
	stale := obj("staging")
	stale.SetResourceVersion("12")
	if err := unstructured.SetNestedField(stale.Object, "stale hostname", "spec", "networking", "hostname"); err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	actorCtx := auth.WithUser(ctx, &auth.User{ID: 39, Username: "alex"})
	b, visible := evaluateServer(actorCtx, rt, 39, "local", ns, stale)
	if !visible {
		t.Fatal("same UID disappeared after controller update")
	}
	projected := projectCurrentServer(actorCtx, b)
	freshHost, _, _ := unstructured.NestedString(projected.Object, "spec", "networking", "hostname")
	if freshHost != "old" || projected.GetResourceVersion() != "15" {
		t.Fatalf("returned stale inventory revision: %v", projected)
	}
	stale.SetUID("previous-server")
	if _, visible := evaluateServer(actorCtx, rt, 39, "local", ns, stale); visible {
		t.Fatal("replaced inventory UID was visible")
	}
	for _, path := range []string{"/servers", "/fleet/servers", "/users/me/servers"} {
		data := call("GET", path, "", 200)
		if strings.Contains(data, "production") || strings.Contains(data, "hidden-field") || !strings.Contains(data, "staging") || !strings.Contains(data, "survival") {
			t.Fatalf("projection %s: %s", path, data)
		}
	}
	call("PUT", "/servers/staging/settings/networking", `{"uid":"uid-staging","resourceVersion":"15","fields":{"hostname":"new","expose":"LoadBalancer"}}`, 403)
	live, err = k.GetServer(ctx, ns, "staging")
	if err != nil {
		t.Fatal(err)
	}
	host, _, _ := unstructured.NestedString(live.Object, "spec", "networking", "hostname")
	if host != "old" {
		t.Fatal("mixed write persisted")
	}
	call("PUT", "/servers/staging/settings/networking", `{"uid":"uid-staging","resourceVersion":"15","fields":{"hostname":"new"}}`, 200)
	live, err = k.GetServer(ctx, ns, "staging")
	if err != nil {
		t.Fatal(err)
	}
	host, _, _ = unstructured.NestedString(live.Object, "spec", "networking", "hostname")
	if host != "new" {
		t.Fatal("authorized edit did not persist")
	}
	preview := func(want string) {
		t.Helper()
		body := call("POST", "/servers/staging/access/preview", `{"requests":[{"action":"settings.networking.edit","selector":{"field":"hostname"},"operation":{"transport":"HTTP","name":"PUT /servers/{name}/settings/networking"},"value":"another"}]}`, 200)
		var decisions []access.Decision
		if err := json.Unmarshal([]byte(body), &decisions); err != nil || len(decisions) != 1 || decisions[0].Status != want {
			t.Fatalf("preview: %s (%v)", body, err)
		}
	}
	preview(access.Permitted)
	exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('host',39,'local','cluster-live',?,'ns-live','settings.networking.view','[{"field":"hostname"}]')`, ns)
	preview(access.Denied)
	call("PUT", "/servers/staging/settings/networking", `{"uid":"uid-staging","resourceVersion":"`+live.GetResourceVersion()+`","fields":{"hostname":"another"}}`, 403)
	if result := call("GET", "/namespaces", "", 200); !strings.Contains(result, ns) {
		t.Fatal(result)
	}
	// A schedule editor can resume an admitted CSI job without repository
	// access, and cannot change its timing or pruning in the same request.
	exec(`UPDATE server_access_memberships SET grants=? WHERE server_name='staging'`,
		`[{"action":"server.view"},{"action":"schedules.view"},{"action":"schedules.resume"},{"action":"backups.view"},{"action":"backups.create"}]`)
	schedule := fleetObject("BackupSchedule", ns, "nightly", "schedule-uid")
	schedule.SetResourceVersion("18")
	schedule.SetAnnotations(map[string]string{access.RecoveryServerUID: "uid-staging"})
	schedule.Object["spec"] = map[string]any{"schedule": "0 2 * * *", "strategy": "volume-snapshot", "volumeSnapshotClassName": "retained-class", "suspend": true, "serverRef": map[string]any{"name": "staging"}}
	if _, err := k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns).Create(ctx, schedule, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	scheduleBody := func(cron string) string {
		next := schedule.DeepCopy()
		unstructured.RemoveNestedField(next.Object, "spec", "volumeSnapshotClassName")
		_ = unstructured.SetNestedField(next.Object, false, "spec", "suspend")
		_ = unstructured.SetNestedField(next.Object, cron, "spec", "schedule")
		data, err := json.Marshal(next.Object)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	previewSchedule := func(cron, want string) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"requests": []previewRequest{{
			Action: "schedules.resume", Operation: recoveryOp("PUT", "/schedules/{name}"),
			Resource: &previewResource{Name: "nightly", UID: "schedule-uid"}, Value: json.RawMessage(scheduleBody(cron)),
		}}})
		if err != nil {
			t.Fatal(err)
		}
		result := call("POST", "/servers/staging/access/preview", string(raw), http.StatusOK)
		var decisions []access.Decision
		if json.Unmarshal([]byte(result), &decisions) != nil || len(decisions) != 1 || decisions[0].Status != want {
			t.Fatalf("schedule preview: %s, want %s", result, want)
		}
	}
	previewSchedule("0 3 * * *", access.Denied)
	previewSchedule("0 2 * * *", access.Permitted)
	call("GET", "/schedules/nightly", "", 200)
	call("PUT", "/schedules/nightly", scheduleBody("0 3 * * *"), 403)
	call("PUT", "/schedules/nightly", scheduleBody("0 2 * * *"), 200)
	savedSchedule, err := k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns).Get(ctx, "nightly", metav1.GetOptions{})
	if err != nil || strAt(savedSchedule, "spec", "volumeSnapshotClassName") != "retained-class" {
		t.Fatalf("resume changed the undisclosed snapshot class: %v, %v", savedSchedule, err)
	}
	exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors) VALUES('schedule',39,'local','cluster-live',?,'ns-live','staging','uid-staging','schedules.view','[]')`, ns)
	hidden := call("GET", "/schedules/nightly", "", 404)
	if missing := call("GET", "/schedules/missing", "", 404); hidden != missing {
		t.Fatalf("hidden and missing schedule errors differ: %q vs %q", hidden, missing)
	}
	if entries := call("GET", "/fleet/schedules", "", 200); strings.Contains(entries, "nightly") {
		t.Fatal(entries)
	}
	panel := httptest.NewServer(r)
	defer panel.Close()
	headers := http.Header{"Cookie": {(&http.Cookie{Name: "gameplane_session", Value: token}).String()}}
	stream, resp, err := websocket.Dial(ctx, strings.Replace(panel.URL, "http://", "ws://", 1)+"/ws/servers/survival/logs?expectedUID=uid-survival", &websocket.DialOptions{HTTPHeader: headers})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.CloseNow() }()
	exec("DELETE FROM server_access_member_roles WHERE user_id=39")
	call("POST", "/servers/survival:restart", "", 404)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("active stream survived revocation for five seconds")
	}

	exec("INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES(39,'cluster-live','ns-live','uid-survival','operator')")
	live, err = k.GetServer(ctx, ns, "survival")
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", "/servers/survival/settings/general", `{"uid":"uid-survival","resourceVersion":"`+live.GetResourceVersion()+`","fields":{"description":"reviewed description"}}`, 200)
	live, err = k.GetServer(ctx, ns, "survival")
	if err != nil {
		t.Fatal(err)
	}
	proposed := live.DeepCopy()
	anno := proposed.GetAnnotations()
	anno["gameplane.local/description"] = "unapproved mixed write"
	proposed.SetAnnotations(anno)
	if err := unstructured.SetNestedField(proposed.Object, "example.invalid/game:changed", "spec", "image"); err != nil {
		t.Fatal(err)
	}
	raw, err := proposed.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", "/servers/survival", string(raw), 403)
	live, err = k.GetServer(ctx, ns, "survival")
	if err != nil {
		t.Fatal(err)
	}
	if image, found, _ := unstructured.NestedString(live.Object, "spec", "image"); found || image != "" || live.GetAnnotations()["gameplane.local/description"] != "reviewed description" {
		t.Fatal("mixed description and image update changed the server")
	}

	for _, name := range []string{"survival", "staging"} {
		server, err := k.GetServer(ctx, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		a := server.GetAnnotations()
		if a == nil {
			a = map[string]string{}
		}
		a["gameplane.local/owner-id"] = "39"
		server.SetAnnotations(a)
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(ctx, server, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('owner-block',39,'local','cluster-live',?,'ns-live','survival','uid-survival','server.view','[]')`, ns)
	call("DELETE", "/servers/survival", "", 404)
	call("POST", "/servers/survival:wipe-data", "", 404)
	call("POST", "/servers/survival:transfer", "", 404)
	call("PUT", "/servers/survival:collaborators", `{"userIds":[]}`, http.StatusNotFound)
	call("GET", "/servers/survival/activity", "", http.StatusNotFound)
	call("POST", "/servers/staging:restart", "", 202)
	exec("DELETE FROM access_blocks WHERE id='owner-block'")
	call("GET", "/servers/survival", "", 200)
	call("GET", "/servers/production", "", 404)
	const retired = "/servers/survival:collaborators"
	const successor = `</servers/survival/access/members?cluster=local&namespace=gameplane-games>; rel="successor-version"`
	request := httptest.NewRequestWithContext(ctx, "PUT", retired, strings.NewReader(`{"userIds":[123]}`))
	request.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
	request.Header.Set("X-Gameplane-CSRF", csrf)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != http.StatusGone || w.Header().Get("Link") != successor {
		t.Fatalf("retired route %d %q %s", w.Code, w.Header().Get("Link"), w.Body)
	}
	_, mcp, err := sessions.CreateMCPToken(ctx, 39, "limited", 7)
	if err != nil {
		t.Fatal(err)
	}
	sftp, _, err := sessions.IssueSFTPSession(ctx, 39, scope.DefaultCluster, "password", 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{"MCP": mcp, "SFTP": sftp} {
		for _, route := range []struct{ method, path string }{
			{"PUT", retired}, {"GET", "/servers/survival/activity"}, {"GET", "/events"}, {"POST", "/servers/survival:transfer"},
		} {
			req := httptest.NewRequestWithContext(ctx, route.method, route.path, nil)
			req.Header.Set("Authorization", "Bearer "+raw)
			out := httptest.NewRecorder()
			r.ServeHTTP(out, req)
			if out.Code != http.StatusForbidden || out.Header().Get("Link") != "" || strings.Contains(out.Body.String(), "alex") {
				t.Fatalf("%s credential %s: %d %s", name, route.path, out.Code, out.Body)
			}
		}
	}
	if got, err := k.GetServer(ctx, ns, "survival"); err != nil || got.GetAnnotations()[collaboratorsAnnotation] != "39" {
		t.Fatalf("old route changed collaborator annotation: %v %v", got, err)
	}
}
