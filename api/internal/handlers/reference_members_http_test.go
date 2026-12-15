package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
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

func TestReferenceMemberDutiesThroughHTTP(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	home, _ := reg.Get("local")
	ns := scope.DefaultNamespace
	seedRole(t, store, "shift-account-lookup", "users:lookup")
	lead := seedUser(t, store, "shift-lead", "shift-account-lookup", "")
	pgBind(t, store, lead, "shift-account-lookup")
	newMember := seedUser(t, store, "teammate", "@assigned-servers-only", "teammate-password")
	owner := seedUser(t, store, "arena-owner", "@assigned-servers-only", "")
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_roles(id,name,grants) VALUES('match-observer','Match observer','[{"action":"server.view"}]')`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"arena", "sibling"} {
		obj := fleetObject("GameServer", ns, name, "server-"+name)
		obj.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(owner, 10)})
		if _, err := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		grants := `[{"action":"server.view"}]`
		if name == "arena" {
			grants = `[{"action":"server.view"},{"action":"members.view"},{"action":"members.invite"},{"action":"power.restart"}]`
		}
		if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES (?,'local',?,?,'local-generation',?,?,?)`, lead, ns, name, "uid-"+ns, "server-"+name, grants); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: lead, Username: "shift-lead"})))
		})
	})
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, rbac.NewFileAccess(reg, reg)))
	MountServerMembers(router, store, audit.New(store))
	MountMemberOptions(router, store)
	path := "/servers/arena/access/members"
	call := func(method, path string, body any, status int) string {
		t.Helper()
		res := rawBindingRequest(t, router, method, path, body)
		if res.Code != status {
			t.Fatalf("%s %s: %d want %d, %s", method, path, res.Code, status, res.Body)
		}
		return res.Body.String()
	}
	grant := func(action string) map[string]string { return map[string]string{"action": action} }
	invite := map[string]any{"subject": "teammate", "operation": "invite", "grants": []any{grant("server.view"), grant("power.restart")}}
	call("GET", path, nil, 200)
	var options access.MemberOptions
	if err := json.Unmarshal([]byte(call("GET", path+"/options", nil, 200)), &options); err != nil {
		t.Fatal(err)
	}
	if options.UID != "server-arena" || options.Owner == nil || options.Owner.Username != "arena-owner" ||
		!options.Management["invite"] || !options.Management["lookupAccounts"] || options.Management["edit"] || options.Management["remove"] || len(options.Decisions) != len(options.Grants) {
		t.Fatalf("unexpected shift-lead options: %+v", options)
	}
	var offered []string
	for i, g := range options.Grants {
		d := options.Decisions[i]
		if g.Action != d.Request.Action || len(d.Grants) != 0 || len(d.Blocks) != 0 {
			t.Fatalf("transfer option leaked a policy source or mismatched its decision: %+v, %+v", g, d)
		}
		if d.Status == access.Permitted {
			offered = append(offered, g.Action)
		}
	}
	if !slices.Contains(offered, "power.restart") || slices.Contains(offered, "power.stop") ||
		slices.ContainsFunc(options.Roles, func(r access.RoleOption) bool { return r.ID == "administrator" }) {
		t.Fatalf("offered rights exceed the permitted grant: %v, %v", offered, options.Roles)
	}
	if !slices.ContainsFunc(options.Roles, func(r access.RoleOption) bool {
		return r.ID == "match-observer" && len(r.Grants) == 1 && r.Grants[0].Action == "server.view"
	}) {
		t.Fatalf("assignable role must explain the permissions it grants: %+v", options.Roles)
	}
	call("GET", "/servers/sibling/access/members/options", nil, 403)
	call("POST", "/servers/sibling/access/members/preview", invite, 403)
	invite["grants"] = []any{grant("server.view"), grant("power.stop")}
	call("POST", path+"/preview", invite, 403)
	invite["grants"] = []any{grant("server.view"), grant("power.restart")}
	var preview struct{ Preview string }
	if err := json.Unmarshal([]byte(call("POST", path+"/preview", invite, 200)), &preview); err != nil || preview.Preview == "" {
		t.Fatal("missing assignment preview", err)
	}
	invite["preview"] = preview.Preview
	// A valid preview cannot be redeemed while the selected account is
	// suspended. Both ID and exact-name invitations conceal that state.
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", newMember); err != nil {
		t.Fatal(err)
	}
	pending := seedUser(t, store, "not-activated", assignedServersOnly, "")
	for _, subject := range []struct {
		id   int64
		name string
	}{{newMember, "teammate"}, {pending, "not-activated"}, {9001, "unknown"}} {
		for _, selector := range []map[string]any{{"subject": subject.name}, {"userId": subject.id}} {
			selector["operation"], selector["grants"], selector["preview"] = "invite", invite["grants"], preview.Preview
			call("POST", path+"/preview", selector, http.StatusNotFound)
			call("POST", path, selector, http.StatusNotFound)
		}
	}
	var added int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM server_access_memberships WHERE user_id IN (?,?)", newMember, pending).Scan(&added); err != nil || added != 0 {
		t.Fatalf("ineligible memberships=%d err=%v", added, err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", newMember); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(call("POST", path+"/preview", invite, 200)), &preview); err != nil || preview.Preview == "" {
		t.Fatal("missing renewed assignment preview", err)
	}
	invite["preview"] = preview.Preview
	call("POST", path, invite, 204)
	if data := call("GET", path, nil, 200); !strings.Contains(data, "teammate") {
		t.Fatal("invited account missing")
	}
	edit := map[string]any{"operation": "edit", "userId": newMember, "grants": []any{grant("server.view")}}
	call("PUT", path+"/"+strconv.FormatInt(newMember, 10), edit, 403)
	call("DELETE", path+"/"+strconv.FormatInt(newMember, 10), map[string]any{"operation": "remove"}, 403)
	if _, err := store.DB.ExecContext(t.Context(), `UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"members.invite"},{"action":"power.restart"}]' WHERE user_id=? AND server_uid='server-arena'`, lead); err != nil {
		t.Fatal(err)
	}
	delete(invite, "preview")
	call("GET", path, nil, 403)
	call("POST", path+"/preview", invite, 403)
	setDuty := func(action string) {
		t.Helper()
		grants, err := json.Marshal([]any{grant("server.view"), grant("members.view"), grant(action), grant("power.restart")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.ExecContext(t.Context(), "UPDATE server_access_memberships SET grants=? WHERE user_id=? AND server_uid='server-arena'", string(grants), lead); err != nil {
			t.Fatal(err)
		}
	}
	memberPath := path + "/" + strconv.FormatInt(newMember, 10)
	remove := map[string]any{"operation": "remove", "userId": newMember}
	setDuty("members.edit")
	checkEditable := func(want bool) {
		t.Helper()
		data := call("GET", path, nil, http.StatusOK)
		var rows []struct {
			ID       int64 `json:"userId"`
			Editable *bool `json:"editable"`
		}
		if err := json.Unmarshal([]byte(data), &rows); err != nil || len(rows) != 2 || strings.Contains(data, "review-privileged") {
			t.Fatalf("membership listing %s, err=%v", data, err)
		}
		for _, row := range rows {
			expected := row.ID == newMember && want
			if row.Editable == nil || *row.Editable != expected {
				t.Fatalf("member %d editable want %v, got %s", row.ID, expected, data)
			}
		}
	}
	checkEditable(true)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace,server_name)
		VALUES('review-privileged','collaborator',?,'local',?,'sibling')`, newMember, ns); err != nil {
		t.Fatal(err)
	}
	checkEditable(true)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE access_reset_review SET server_name='arena' WHERE id='review-privileged'"); err != nil {
		t.Fatal(err)
	}
	checkEditable(false)
	call("POST", path+"/preview", edit, http.StatusForbidden)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE access_reset_review SET source='supplemental',namespace='*',server_name='' WHERE id='review-privileged'"); err != nil {
		t.Fatal(err)
	}
	checkEditable(false)
	call("POST", path+"/preview", edit, http.StatusForbidden)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE access_reset_review SET disposition='keep-removed' WHERE id='review-privileged'"); err != nil {
		t.Fatal(err)
	}
	checkEditable(true)
	if err := json.Unmarshal([]byte(call("POST", path+"/preview", edit, 200)), &preview); err != nil {
		t.Fatal(err)
	}
	edit["preview"] = preview.Preview
	call("PUT", memberPath, edit, 204)
	call("DELETE", memberPath, remove, 403)
	setDuty("members.remove")
	call("PUT", memberPath, edit, 403)
	if err := json.Unmarshal([]byte(call("POST", path+"/preview", remove, 200)), &preview); err != nil {
		t.Fatal(err)
	}
	remove["preview"] = preview.Preview
	call("DELETE", memberPath, remove, 204)
	if data := call("GET", path, nil, 200); strings.Contains(data, "teammate") {
		t.Fatal("removed account still listed")
	}

	// A panel still open on the original UID cannot inspect the new audience,
	// submit its cached preview, or target an adjacent visible server.
	setDuty("members.invite")
	delete(invite, "preview")
	if err := json.Unmarshal([]byte(call("POST", path+"/preview", invite, 200)), &preview); err != nil {
		t.Fatal(err)
	}
	invite["preview"] = preview.Preview
	servers := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	if err := servers.Delete(t.Context(), "arena", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement := fleetObject("GameServer", ns, "arena", "arena-replacement")
	replacement.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(owner, 10)})
	if _, err := servers.Create(t.Context(), replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// Restore the same management authority independently, so denial cannot
	// be attributed merely to the first assignment disappearing.
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		SELECT user_id,cluster,namespace,server_name,registration_uid,namespace_uid,'arena-replacement',grants
		FROM server_access_memberships WHERE server_uid='server-arena' AND user_id=?`, lead); err != nil {
		t.Fatal(err)
	}
	pinned := func(method, path, uid string, body any, want int) string {
		t.Helper()
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("X-Gameplane-Server-UID", uid)
			router.ServeHTTP(w, r)
		})
		res := rawBindingRequest(t, h, method, path, body)
		if res.Code != want {
			t.Fatalf("%s %s with UID %s: %d %s", method, path, uid, res.Code, res.Body)
		}
		return res.Body.String()
	}
	for _, read := range []string{path, path + "/options"} {
		pinned(http.MethodGet, read, "server-arena", nil, http.StatusConflict)
	}
	pinned(http.MethodPost, path+"/preview", "server-arena", invite, http.StatusConflict)
	pinned(http.MethodPost, path, "server-arena", invite, http.StatusConflict)
	pinned(http.MethodPut, memberPath, "server-arena", edit, http.StatusConflict)
	pinned(http.MethodDelete, memberPath, "server-arena", remove, http.StatusConflict)
	pinned(http.MethodGet, "/servers/sibling/access/members", "arena-replacement", nil, http.StatusConflict)
	pinned(http.MethodPost, path, "arena-replacement", invite, http.StatusConflict)
	if got := pinned(http.MethodGet, path, "arena-replacement", nil, http.StatusOK); !strings.Contains(got, "shift-lead") || strings.Contains(got, "teammate") {
		t.Fatalf("old member appeared on replacement: %s", got)
	}
}
