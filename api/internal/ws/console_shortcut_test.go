package ws

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/gameaction"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type shortcutRoute struct {
	rt   *access.Runtime
	p    *proxy
	post func(payload string, status int, raw string)
}

const consoleShortcutGrants = `[{"action":"server.view"},{"action":"console.send"},{"action":"logs.live"}]`

func newShortcutRoute(t *testing.T, spec map[string]any, stdin stdinWriter, grants string) shortcutRoute {
	t.Helper()
	ctx, store, k, reg := newGameRouteFixture(t, spec, grants)
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(ctx, "tmplx", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "gameplane.local/v1alpha1", Kind: "Module", Name: "fixture", UID: "module-uid", Controller: boolPtr(true),
	}})
	if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	p := &proxy{k: k, stdin: stdin}
	router := chi.NewRouter()
	router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	router.Post("/servers/{name}/actions/run", p.agentAction())
	post := func(payload string, status int, raw string) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/alpha/actions/run", strings.NewReader(payload)))
		if rec.Code != status {
			t.Fatalf("%s returned %d, want %d", payload, rec.Code, status)
		}
		if status != http.StatusOK {
			if strings.Contains(rec.Body.String(), "Saved the game") || strings.Contains(rec.Body.String(), "private") || strings.Contains(rec.Body.String(), `"raw"`) {
				t.Fatal("failed shortcut disclosed console data")
			}
			return
		}
		var got actionRunResp
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.OK || got.Raw != raw {
			t.Fatalf("unexpected response %s, want success with raw %q", rec.Body, raw)
		}
	}
	return shortcutRoute{rt: rt, p: p, post: post}
}

func unturnedShortcut(t *testing.T, stdin *fakeStdinWriter) shortcutRoute {
	t.Helper()
	f := newShortcutRoute(t, map[string]any{
		"game": "unturned", "image": "image", "consoleMode": "pty",
		"capabilities": map[string]any{"actions": []any{
			map[string]any{"id": "list-players", "transport": "stdin", "command": "Players"},
			map[string]any{"id": "kick-player", "transport": "stdin", "command": "Kick {{.Params.player}}/{{.Params.reason}}", "params": []any{
				map[string]any{"name": "player", "type": "string", "required": true},
				map[string]any{"name": "reason", "type": "string", "default": "No reason given"},
			}},
			map[string]any{"id": "save-world", "transport": "stdin", "command": "Save"},
			map[string]any{"id": "custom", "transport": "stdin", "command": "{{.Params.line}}", "params": []any{
				map[string]any{"name": "line", "type": "string", "required": true},
			}},
		}},
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "save", "action": "actions.run", "selector": map[string]any{"actionId": "save-world"}},
		}},
	}, stdin, consoleShortcutGrants)
	installShortcutPod(t, f.p.k)
	return f
}

func installShortcutPod(t *testing.T, k *kube.Client) {
	t.Helper()
	const ns = scope.DefaultNamespace
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{
		Name: "alpha", Namespace: ns, UID: "ss-uid",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "alpha", UID: "gs-uid", Controller: boolPtr(true),
		}},
	}}
	if _, err := k.Typed.AppsV1().StatefulSets(ns).Create(t.Context(), ss, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Typed.CoreV1().Pods(ns).Create(t.Context(), newPod("alpha-0", nil, false), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleShortcutPTY(t *testing.T) {
	const ns = scope.DefaultNamespace
	const list = `{"id":"list-players"}`
	const kick = `{"id":"kick-player","params":{"player":"Alex","reason":"bad behavior"}}`
	ctx := t.Context()
	stdin := &fakeStdinWriter{output: "private: Alex\r\n"}
	f := unturnedShortcut(t, stdin)
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("PTY shortcut called agent route %s", r.URL.Path)
		http.NotFound(w, r)
	}))
	defer agent.Close()
	f.p.transport = testDirectTransport(agent)
	check := func(payload string, status int, command string) {
		t.Helper()
		stdin.called = false
		f.post(payload, status, "private: Alex")
		if stdin.called != (command != "") {
			t.Fatalf("attach called=%v for %s", stdin.called, payload)
		}
		if stdin.called && (!stdin.capture || stdin.ns != ns || stdin.pod != "alpha-0" || stdin.container != "game" ||
			len(stdin.lines) != 1 || stdin.lines[0] != command) {
			t.Fatalf("unexpected attach for %s: capture=%v lines=%q", payload, stdin.capture, stdin.lines)
		}
	}
	check(list, 200, "Players")
	check(kick, 200, "Kick Alex/bad behavior")
	check(`{"id":"kick-player","params":{"player":"Alex"}}`, 200, "Kick Alex/No reason given")
	check(`{"id":"kick-player","params":{"player":"Alex","target":"another"}}`, 400, "")
	check(`{"id":"kick-player","params":{"player":"Alex","reason":"bye\nshutdown"}}`, 400, "")
	if _, err := f.rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('hold',42,'local','registration',?,'ns','alpha','gs-uid','players.kick','[]')`, ns); err != nil {
		t.Fatal(err)
	}
	check(kick, 403, "")
	check(`{"id":"custom","params":{"line":"Kick Alex/reason"}}`, 403, "")
	check(`{"id":"custom","params":{"line":"AdjustArena south"}}`, 200, "AdjustArena south")

	stdin.afterWrite = func() {
		pods := f.p.k.Typed.CoreV1().Pods(ns)
		if err := pods.Delete(ctx, "alpha-0", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		replacement := newPod("alpha-0", nil, false)
		replacement.UID = "replacement"
		if _, err := pods.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	check(list, 403, "Players")
	stdin.afterWrite = func() {
		if _, err := f.rt.Store.DB.ExecContext(ctx, `UPDATE server_access_memberships SET grants='[{"action":"server.view"}]' WHERE user_id=42`); err != nil {
			t.Fatal(err)
		}
	}
	check(list, 403, "Players")
	check(`{"id":"list-players","consoleShortcut":true}`, 403, "")
}

func assignOnlyGameCommand(ctx context.Context, t *testing.T, rt *access.Runtime, ref sa.PermissionReference) {
	t.Helper()
	grants, err := json.Marshal([]sa.Grant{{Action: "server.view"}, {Action: "actions.run", TemplatePermission: &ref}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Store.DB.ExecContext(ctx, "UPDATE server_access_memberships SET grants=? WHERE user_id=42", string(grants)); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleShortcutDowngradeToNamedCommand(t *testing.T) {
	ctx := t.Context()
	stdin := &fakeStdinWriter{output: "private terminal reply"}
	f := unturnedShortcut(t, stdin)
	server, err := f.rt.Resolve(ctx, scope.DefaultCluster, scope.DefaultNamespace, "alpha")
	if err != nil || len(server.Candidate.Permissions) != 1 {
		t.Fatalf("resolve Save permission: %+v, %v", server.Candidate, err)
	}
	c := server.Candidate
	publishGameCommands(ctx, t, f.rt, c, access.PublicationChange{Operation: "approve"})
	stdin.afterWrite = func() {
		assignOnlyGameCommand(ctx, t, f.rt, sa.PermissionReference{Template: c.Identity, ID: "save", Definition: c.Permissions[0].Definition})
	}
	const save = `{"id":"save-world","consoleShortcut":true}`
	f.post(save, 403, "")
	if !stdin.called || !stdin.capture {
		t.Fatal("expected an in-flight console reply before the grant changed")
	}
	*stdin = fakeStdinWriter{output: "private terminal reply"}
	f.post(save, 200, "")
	if !stdin.called || stdin.capture || len(stdin.lines) != 1 || stdin.lines[0] != "Save" {
		t.Fatal("the named command must run without requesting console output")
	}
}

func TestIndividuallyPublishedQuickActionRequiresAssignment(t *testing.T) {
	ctx := t.Context()
	stdin := &fakeStdinWriter{output: "private console output"}
	f := newShortcutRoute(t, map[string]any{
		"game": "unturned", "image": "image", "consoleMode": "pty",
		"capabilities": map[string]any{"actions": []any{
			map[string]any{"id": "save-world", "transport": "stdin", "command": "Save"},
			map[string]any{"id": "set-day", "transport": "stdin", "command": "Day"},
		}},
	}, stdin, `[{"action":"server.view"}]`)
	installShortcutPod(t, f.p.k)
	server, err := f.rt.Resolve(ctx, scope.DefaultCluster, scope.DefaultNamespace, "alpha")
	c := server.Candidate
	if err != nil || len(c.Permissions) != 0 || len(c.QuickActions) != 2 {
		t.Fatalf("expected two generated choices, got %+v, %v", c, err)
	}
	const save = `{"id":"save-world","consoleShortcut":true}`
	const sibling = `{"id":"set-day"}`
	const id = "quick:save-world"
	f.post(save, 403, "")
	publishGameCommands(ctx, t, f.rt, c, access.PublicationChange{Operation: "publish-permission", ID: id})
	published, err := access.ReadPublication(ctx, f.rt.Store.DB, c.Identity)
	definition := published.Permissions[id].Definition
	if err != nil || len(published.Permissions) != 1 || definition == "" {
		t.Fatalf("expected only %s to be published: %+v, %v", id, published.Permissions, err)
	}
	f.post(save, 403, "")
	assignOnlyGameCommand(ctx, t, f.rt, sa.PermissionReference{Template: c.Identity, ID: id, Definition: definition})
	f.post(sibling, 403, "")
	f.post(`{"id":"save-world","params":{"target":"unexpected"}}`, 400, "")
	if stdin.called {
		t.Fatal("an unassigned command reached the terminal")
	}
	f.post(save, 200, "")
	if !stdin.called || stdin.capture || len(stdin.lines) != 1 || stdin.lines[0] != "Save" {
		t.Fatal("expected only the assigned Save command without console capture")
	}
	*stdin = fakeStdinWriter{afterWrite: func() {
		if _, err := f.rt.Store.DB.ExecContext(ctx, `UPDATE server_access_memberships SET grants='[{"action":"server.view"}]' WHERE user_id=42`); err != nil {
			t.Fatal(err)
		}
	}}
	f.post(save, 403, "")
	if !stdin.called || stdin.capture {
		t.Fatal("expected a silent delegated action to lose its assignment after dispatch")
	}
	stdin.called = false
	f.post(save, 403, "")
	if stdin.called {
		t.Fatal("revoked action reached the terminal again")
	}
}

func TestDelegatedSaveRechecksAssignmentBeforeReturningAcknowledgement(t *testing.T) {
	ctx := t.Context()
	f := newShortcutRoute(t, map[string]any{
		"game": "minecraft-java", "image": "image", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{map[string]any{"id": "save", "command": "save-all flush"}}},
	}, panicStdinWriter{t: t}, `[{"action":"server.view"}]`)
	srv, err := f.rt.Resolve(ctx, scope.DefaultCluster, scope.DefaultNamespace, "alpha")
	if err != nil || len(srv.Candidate.QuickActions) != 1 {
		t.Fatalf("resolve installed Save: %+v, %v", srv.Candidate, err)
	}
	choice := srv.Candidate.QuickActions[0]
	publishGameCommands(ctx, t, f.rt, srv.Candidate, access.PublicationChange{Operation: "publish-permission", ID: choice.ID})
	assignOnlyGameCommand(ctx, t, f.rt, sa.PermissionReference{Template: srv.Candidate.Identity, ID: choice.ID, Definition: choice.Definition})
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body actionRunReq
		if r.URL.Path != "/v1/targets/gs-uid/scoped/actions/run" || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body.ID != "save" || body.Definition != gameaction.Definition([]string{"save-all flush"}, nil) {
			t.Errorf("unexpected Save dispatch to %s: %+v", r.URL, body)
		}
		switch calls.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `{"ok":false,"raw":"private"}`)
			return
		case 3:
			if _, err := f.rt.Store.DB.ExecContext(r.Context(), `UPDATE server_access_memberships SET grants='[{"action":"server.view"}]' WHERE user_id=42`); err != nil {
				t.Error(err)
			}
		}
		_, _ = io.WriteString(w, `{"ok":true,"raw":"Saved the game"}`)
	}))
	defer agent.Close()
	f.p.transport = testDirectTransport(agent)
	const save = `{"id":"save"}`
	f.post(`{"id":"save","params":{"unused":""}}`, 400, "")
	f.post(save, 502, "")
	f.post(save, 200, "Saved the game")
	f.post(save, 403, "")
	f.post(save, 403, "")
	if calls.Load() != 3 {
		t.Fatalf("expected three authorized dispatches, got %d", calls.Load())
	}
}

func TestConsoleShortcutRCON(t *testing.T) {
	f := newShortcutRoute(t, map[string]any{
		"game": "vintage-story", "image": "image", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{map[string]any{"id": "list-players", "command": "list clients"}}},
	}, panicStdinWriter{t: t}, consoleShortcutGrants)
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body actionRunReq
		if r.Method != http.MethodPost || r.URL.Path != "/v1/targets/gs-uid/scoped/actions/run" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.ID != "list-players" || len(body.Params) != 0 ||
			body.Definition != gameaction.Definition([]string{"list clients"}, nil) {
			t.Errorf("unexpected action request %s %s %+v", r.Method, r.URL, body)
		}
		switch calls.Add(1) {
		case 2:
			_, _ = io.WriteString(w, `{"ok":true,"raw":"private","Raw":"private alias"}`)
			return
		case 3:
			if _, err := f.rt.Store.DB.ExecContext(r.Context(), `UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"console.send"}]' WHERE user_id=42`); err != nil {
				t.Error(err)
			}
		}
		_, _ = io.WriteString(w, `{"ok":true,"raw":"private: Alex"}`)
	}))
	defer agent.Close()
	f.p.transport = testDirectTransport(agent)
	const list = `{"id":"list-players","definition":"client-supplied"}`
	f.post(`{"id":"list-players","params":{"player":"Alex"}}`, 400, "")
	f.post(list, 200, "private: Alex")
	f.post(list, 502, "")
	f.post(list, 403, "")
	f.post(list, 403, "")
	if calls.Load() != 3 {
		t.Fatalf("expected exactly three agent dispatches, got %d", calls.Load())
	}
}
