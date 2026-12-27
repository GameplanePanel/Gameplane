package handlers

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Exercise the release seeds on a real session as its only assignment changes.
// The same assertions must hold when the assignment comes from a workload role.
func TestShippedRolesThroughHTTP(t *testing.T) {
	for _, source := range []string{"direct", "inherited"} {
		t.Run(source, func(t *testing.T) {
			checkShippedRoles(t, source)
		})
	}
}

func shippedRoleClient(t *testing.T) *kube.Client {
	t.Helper()
	raw, err := os.ReadFile("../../../gp-module/pkg/serveraccess/testdata/tf2.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	const publisher = "oci:ghcr.io/gameplanepanel/gameplane-modules/team-fortress-2#spki-sha256:65af02818586c7c72dbd3489e6e2ed5cb2da7e593c537942cb0bd3afec2d9594"
	k, _ := verifiedTemplateClient(t, "local", "match-server", publisher, spec)
	ctx := t.Context()
	const ns = scope.DefaultNamespace
	server, err := k.GetServer(ctx, ns, "arena")
	if err != nil {
		t.Fatal(err)
	}
	server.Object["status"] = map[string]any{"phase": "Running", "message": "private details"}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).UpdateStatus(ctx, server, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{"server-local", "replaced"} {
		ev := newEvent(uid, "GameServer", "arena", "Normal", "Started", "private event", "kubelet", time.Now())
		if uid == "server-local" {
			ev.InvolvedObject.UID = server.GetUID()
		}
		if _, err := k.Typed.CoreV1().Events(ns).Create(ctx, ev, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	backup := fleetObject("Backup", ns, "nightly", "backup-uid")
	backup.SetResourceVersion("3")
	stampRecovery(backup, access.RecoveryServerUID, string(server.GetUID()))
	backup.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}}
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Create(ctx, backup, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return k
}

func checkShippedRoles(t *testing.T, source string) {
	t.Helper()
	ctx := t.Context()
	store := newTestStore(t)
	k := shippedRoleClient(t)
	reg := kube.NewRegistry("local")
	reg.Set("local", k)
	rt := &access.Runtime{Registry: reg, Store: store, OperatorNamespace: publicationOperatorNS}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	router := chi.NewRouter()
	router.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil))
	auditor := audit.New(store)
	MountUsers(router, store, sessions, reg, auditor)
	MountServerMembers(router, store, auditor)
	MountResources(router, reg, store)
	MountLifecycle(router, reg)
	MountOwnership(router, reg, store)
	MountServerSettings(router, reg, auditor)
	MountPodEvents(router, reg)
	MountSecuritySettings(router, reg, auditor)

	// Stop at transport handoff. Require a revalidated current binding and
	// the effective file policy the proxy would send to the agent.
	stream := func(w http.ResponseWriter, req *http.Request) {
		b, ok := access.ServerFrom(req.Context())
		if !ok || b.Server.Target.UID != "server-local" || b.Revalidate == nil || !b.Revalidate(req.Context(), b.Snapshot.UserID) {
			t.Fatal("missing current server authorization at dispatch")
		}
		w.WriteHeader(http.StatusNoContent)
	}
	router.Get("/ws/servers/{name}/logs", stream)
	router.Get("/ws/servers/{name}/console", stream)
	router.Get("/servers/{name}/logs/history", stream)
	router.Post("/servers/{name}/files/write", func(w http.ResponseWriter, req *http.Request) {
		policy, ok := rbac.BoundFilePolicy(req.Context())
		if !ok || policy.UID != "server-local" || !policy.Allows("files.write", req.URL.Query().Get("path")) {
			t.Fatal("missing reviewed write policy")
		}
		stream(w, req)
	})
	login := func(id int64) http.Handler {
		t.Helper()
		token, csrf, err := sessions.Create(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			req.Header.Set("X-Gameplane-CSRF", csrf)
			router.ServeHTTP(w, req)
		})
	}
	admin := login(bindingTestAdmin(t, store))
	user := seedUserContext(ctx, t, store, "role-holder", assignedServersOnly, "role-holder-password")
	pgBindContext(ctx, t, store, user, assignedServersOnly)
	actor := login(user)
	request := func(as http.Handler, method, path string, body any, want int) []byte {
		t.Helper()
		rec := rawBindingRequest(t, as, method, path, body)
		if rec.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, want, rec.Body)
		}
		return rec.Body.Bytes()
	}
	const members = "/servers/arena/access/members"
	grant := func(as http.Handler, id int64, operation, role string) {
		t.Helper()
		change := memberChange{Operation: operation, UserID: id, DirectAssignment: access.DirectAssignment{RoleIDs: []string{role}}}
		var receipt struct{ Preview string }
		if err := json.Unmarshal(request(as, "POST", members+"/preview", change, 200), &receipt); err != nil || receipt.Preview == "" {
			t.Fatalf("missing %s preview: %v", role, err)
		}
		change.Preview = receipt.Preview
		if operation == "invite" {
			request(as, "POST", members, change, 204)
			return
		}
		request(as, "PUT", members+"/"+strconv.FormatInt(id, 10), change, 204)
	}
	apply := func(role string) {
		t.Helper()
		if source == "direct" {
			op := "edit"
			if role == sa.Viewer {
				op = "invite"
			}
			grant(admin, user, op, role)
			return
		}
		op := "edit"
		if role == sa.Viewer {
			op = "create"
		}
		const ns = scope.DefaultNamespace
		commitScopeRole(t, admin, op, "shift", "?cluster=local&namespace="+ns, map[string]any{"serverRoleIds": []string{role}})
		if op == "create" {
			binding := addBindingReq{Cluster: "local", Namespace: ns, RoleName: "shift"}
			response := remoteBindingRequest(t, admin, "POST", "/users/"+strconv.FormatInt(user, 10)+"/bindings", binding)
			if response.Code != 201 {
				t.Fatalf("assign scope: %d %s", response.Code, response.Body)
			}
		}
	}
	call := func(method, path string, body any, want int) []byte {
		t.Helper()
		return request(actor, method, path, body, want)
	}
	const server = "/servers/arena"
	const file = server + "/files/write?path=tf/cfg/"
	call("GET", server, nil, 404)
	apply(sa.Viewer)
	status := string(call("GET", server, nil, 200))
	if !strings.Contains(status, "Running") || strings.Contains(status, "private details") {
		t.Fatalf("unexpected status projection %s", status)
	}
	var events []PodEvent
	if err := json.Unmarshal(call("GET", server+"/events", nil, 200), &events); err != nil || len(events) != 1 || events[0].ID != "server-local" || events[0].Source != "" || events[0].Message != "" {
		t.Fatalf("unexpected filtered events %+v (%v)", events, err)
	}
	checkPower := func(restart, transport int) {
		t.Helper()
		call("POST", server+":restart", nil, restart)
		for _, route := range []string{"/ws" + server + "/logs", "/ws" + server + "/console", server + "/logs/history"} {
			call("GET", route, nil, transport)
		}
	}
	checkPower(403, 403)
	apply(sa.PowerUser)
	checkPower(202, 204)
	call("POST", file+"motd_text.txt", "welcome", 403)
	apply(sa.Operator)
	call("POST", file+"motd_text.txt", "welcome", 204)
	call("POST", file+"server.cfg", "unreviewed", 403)
	call("PUT", server+"/settings/general", sectionData{UID: "server-local", ResourceVersion: "1", Fields: map[string]any{"description": "reviewed"}}, 200)
	call("GET", members, nil, 403)
	const deletion = "/backups/nightly?expectedUID=backup-uid&expectedResourceVersion=3"
	call("DELETE", deletion, nil, 404)
	apply(sa.Administrator)
	teammate := seedUserContext(ctx, t, store, "teammate", assignedServersOnly, "teammate-password")
	pgBindContext(ctx, t, store, teammate, assignedServersOnly)
	grant(admin, teammate, "invite", sa.Viewer)
	other := login(teammate)
	request(other, "POST", server+":restart", nil, 403)
	call("POST", members+"/preview", memberChange{Operation: "edit", UserID: teammate, DirectAssignment: access.DirectAssignment{RoleIDs: []string{sa.Administrator}}}, 403)
	grant(actor, teammate, "edit", sa.PowerUser)
	request(other, "POST", server+":restart", nil, 202)
	call("DELETE", deletion, nil, 204)
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(scope.DefaultNamespace).Get(ctx, "nightly", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("backup still present or inaccessible: %v", err)
	}
	call("DELETE", server, nil, 403)
	call("POST", server+":wipe-data", map[string]string{"confirm": "arena"}, 403)
	call("POST", server+":transfer", map[string]int64{"userId": teammate}, 403)
	call("POST", "/servers", map[string]any{"metadata": map[string]string{"name": "sibling"}}, 403)
	call("PUT", "/security-settings", map[string]bool{"allowRootOverrides": true}, 403)
}

func TestOperatorWithoutReviewedPathsThroughHTTP(t *testing.T) {
	rt, user, k, gs := inlineTestPlacement(t)
	const ns = scope.DefaultNamespace
	const server = "/servers/arena"
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := rt.Store.DB.ExecContext(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES (?,'local',?,'arena','local-generation',?,'server-uid','[]')`, user.ID, ns, "uid-"+ns)
	exec(`INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id)
		VALUES (?,'local-generation',?,'server-uid',?)`, user.ID, "uid-"+ns, sa.Viewer)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountServerSettings(r, rt.Registry, nil)
	r.Post("/servers/{name}/files/write", func(http.ResponseWriter, *http.Request) {
		t.Fatal("unreviewed file write reached the agent proxy")
	})
	check := func(value, decision string, status int, stored string) {
		t.Helper()
		req := []previewRequest{
			{Action: "settings.general.edit", Selector: sa.Selector{Field: "description"}, Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/general"}, Value: value},
			{Action: "files.write", Selector: sa.Selector{Path: "server.cfg", Mode: "exact"}, Operation: access.Projection("files.write"), Value: "file"},
		}
		body := map[string]any{"expectedUid": string(gs.GetUID()), "requests": req}
		rr := doWithUserContext(ctx, t, r, http.MethodPost, server+"/access/preview", body, user)
		var d []access.Decision
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &d) != nil || len(d) != 2 || d[0].Status != decision || d[1].Status != access.Denied {
			t.Fatalf("%s preview = %d %s", value, rr.Code, rr.Body)
		}
		if rr := doWithUserContext(ctx, t, r, http.MethodPost, server+"/files/write?path=server.cfg", "changed", user); rr.Code != 403 {
			t.Fatalf("%s file write = %d %s", value, rr.Code, rr.Body)
		}
		data := sectionData{UID: string(gs.GetUID()), ResourceVersion: gs.GetResourceVersion(), Fields: map[string]any{"description": value}}
		if rr := doWithUserContext(ctx, t, r, http.MethodPut, server+"/settings/general", data, user); rr.Code != status {
			t.Fatalf("%s save = %d %s, want %d", value, rr.Code, rr.Body, status)
		}
		live, err := k.GetServer(ctx, ns, gs.GetName())
		if err != nil || live.GetAnnotations()["gameplane.local/description"] != stored {
			t.Fatalf("%s description: %v, %v", value, live, err)
		}
		gs = live
	}
	check("viewer", access.Denied, 403, "")
	exec("UPDATE server_access_member_roles SET role_id=? WHERE user_id=?", sa.Operator, user.ID)
	check("operator", access.Permitted, 200, "operator")
	exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('description',?,'local','local-generation',?,?,'arena','server-uid','settings.general.edit','[{"field":"description"}]')`, user.ID, ns, "uid-"+ns)
	check("blocked", access.Denied, 403, "operator")
}
