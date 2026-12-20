package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestLocalRoleScopeAndLifecycle(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	ns := scope.DefaultNamespace
	home, _ := reg.Get("local")
	for _, n := range []string{"arena", "sibling"} {
		obj := fleetObject("GameServer", ns, n, "server-"+n)
		if _, err := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	admin := bindingTestAdmin(t, store)
	lead := seedUser(t, store, "role-manager", "@assigned-servers-only", "")
	member := seedUser(t, store, "role-recipient", "@assigned-servers-only", "recipient-password")
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'local-generation',?,'server-arena','local',?,'arena','[{"action":"server.view"},{"action":"members.view"},{"action":"members.invite"},{"action":"power.restart"}]')`, lead, "uid-"+ns, ns); err != nil {
		t.Fatal(err)
	}
	actor := lead
	sessions := auth.NewSessionStore(store)
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			perms, err := sessions.LoadPerms(r.Context(), actor)
			if err != nil {
				t.Fatal(err)
			}
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: actor, Perms: perms})))
		})
	})
	auditor := audit.New(store)
	router.Use(audit.Middleware(auditor))
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, rbac.NewFileAccess(reg, reg)))
	MountServerMembers(router, store, auditor)
	MountMemberOptions(router, store)
	call := func(method, path, uid string, body any, want int) []byte {
		t.Helper()
		pinned := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("X-Gameplane-Server-UID", uid)
			router.ServeHTTP(w, r)
		})
		res := rawBindingRequest(t, pinned, method, path, body)
		if res.Code != want {
			t.Fatalf("%s %s got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res.Body.Bytes()
	}
	const path, uid = "/servers/arena/access/roles", "server-arena"
	form := map[string]any{"name": " Match crew ", "grants": []sa.Grant{{Action: "server.view"}, {Action: "power.restart"}}}
	call("POST", path, "wrong-uid", form, 409)
	call("POST", path, uid, map[string]any{"name": "Too broad", "grants": []sa.Grant{{Action: "power.stop"}}}, 403)
	call("POST", path, uid, map[string]any{"name": "Unknown", "grants": []sa.Grant{{Action: "future.operation"}}}, 400)
	var role access.RoleOption
	if err := json.Unmarshal(call("POST", path, uid, form, 201), &role); err != nil || role.Name != "Match crew" || role.ID == "" || !role.ServerOnly {
		t.Fatalf("invalid new local role: %+v %v", role, err)
	}
	call("POST", path, uid, form, 409)
	call("DELETE", path+"/"+role.ID, uid, nil, 403)
	actor = admin
	call("DELETE", path+"/viewer", uid, nil, 404)
	call("DELETE", "/servers/sibling/access/roles/"+role.ID, "server-sibling", nil, 404)
	var sibling access.MemberOptions
	if err := json.Unmarshal(call("GET", "/servers/sibling/access/members/options", "server-sibling", nil, 200), &sibling); err != nil || slices.ContainsFunc(sibling.Roles, func(r access.RoleOption) bool { return r.ID == role.ID }) {
		t.Fatalf("sibling role options: %+v, %v", sibling, err)
	}
	shared, err := db.ServerRoles(ctx, store.DB)
	if err != nil || slices.ContainsFunc(shared, func(r db.LiveServerRole) bool { return r.ID == role.ID }) {
		t.Fatalf("local role in the panel library: %v, %v", shared, err)
	}
	if _, err := db.PreviewServerRole(ctx, store.DB, role.ID, db.ServerRoleChange{Operation: "edit", Name: "Hijacked"}); !errors.Is(err, db.ErrAccessConflict) {
		t.Fatalf("global edit accepted local ID: %v", err)
	}
	if _, err := readInheritedRole(ctx, store.DB, role.ID); !errors.Is(err, errScopeRoleMissing) {
		t.Fatalf("local role exposed for workload inheritance: %v", err)
	}
	assignment := access.DirectAssignment{RoleIDs: []string{role.ID}}
	target := access.Target{Cluster: "local", RegistrationUID: "local-generation", Namespace: ns, NamespaceUID: "uid-" + ns, UID: uid, Name: "arena"}
	if _, err := access.TransferSet(ctx, store.DB, target, assignment, nil); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*access.Target){func(t *access.Target) { t.RegistrationUID = "replacement" }, func(t *access.Target) { t.NamespaceUID = "replacement" }, func(t *access.Target) { t.UID = "replacement" }} {
		mismatch := target
		change(&mismatch)
		if _, err := access.TransferSet(ctx, store.DB, mismatch, assignment, assignment.RoleIDs); !errors.Is(err, db.ErrAccessChange) {
			t.Fatalf("role transferred to other UID: %+v %v", mismatch, err)
		}
	}
	members := "/servers/arena/access/members"
	invitation := map[string]any{"operation": "invite", "userId": member, "roleIds": []string{role.ID}}
	var preview struct{ Preview string }
	if err := json.Unmarshal(call("POST", members+"/preview", uid, invitation, 200), &preview); err != nil {
		t.Fatal(err)
	}
	invitation["preview"] = preview.Preview
	call("POST", members, uid, invitation, 204)
	saved, err := access.Load(ctx, store, member, target)
	if err != nil || !saved.HasServerRole(role.ID) {
		t.Fatalf("saved local role failed to resolve: %v", err)
	}
	call("DELETE", path+"/"+role.ID, uid, nil, 409)
	remove := map[string]any{"operation": "remove", "userId": member}
	if err := json.Unmarshal(call("POST", members+"/preview", uid, remove, 200), &preview); err != nil {
		t.Fatal(err)
	}
	remove["preview"] = preview.Preview
	call("DELETE", members+"/"+strconv.FormatInt(member, 10), uid, remove, 204)
	call("DELETE", path+"/"+role.ID, uid, nil, 204)
	call("DELETE", path+"/"+role.ID, uid, nil, 404)
	var count int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM deleted_server_role_ids WHERE id=?", role.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("deleted role ID was not reserved: %v", err)
	}
	for _, operation := range []string{"create-server-role", "delete-server-role"} {
		var reason string
		err := store.DB.QueryRowContext(ctx, `SELECT e.reason FROM audit_events e JOIN audit_scope_targets a ON a.event_id=e.id
			WHERE e.target=? AND a.operation=? AND a.subject='arena' AND a.server_uid=? AND a.registration_uid='local-generation' AND a.namespace_uid=?`,
			role.ID, operation, uid, "uid-"+ns).Scan(&reason)
		var receipt struct {
			Operation, ServerUID string
			Role                 access.RoleOption
		}
		if err != nil || json.Unmarshal([]byte(reason), &receipt) != nil || receipt.Operation != operation || receipt.ServerUID != uid ||
			receipt.Role.ID != role.ID || !receipt.Role.ServerOnly || len(receipt.Role.Grants) != 2 {
			t.Fatalf("missing server role audit for %s: %v %s", operation, err, reason)
		}
	}
	// A withdrawn template permission must not make a removable server role
	// disappear from management, or return it to the assignment picker.
	const stale = "srv-withdrawn"
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_roles(id,name,grants,target_registration_uid,target_namespace_uid,target_server_uid)
		VALUES (?,'Former match host','[{"action":"server.view","templatePermission":{"template":"removed","id":"view","definition":"old"}}]',?,?,?)`,
		stale, target.RegistrationUID, target.NamespaceUID, target.UID); err != nil {
		t.Fatal(err)
	}
	var homeOptions access.MemberOptions
	if err := json.Unmarshal(call("GET", members+"/options", uid, nil, 200), &homeOptions); err != nil {
		t.Fatal(err)
	}
	isStale := func(r access.RoleOption) bool { return r.ID == stale }
	if slices.ContainsFunc(homeOptions.Roles, isStale) || !slices.ContainsFunc(homeOptions.UnassignableLocalRoles, isStale) {
		t.Fatal("withdrawn local role must appear only in the removable definitions")
	}
	call("DELETE", path+"/"+stale, uid, nil, 204)
}
