package handlers

import (
	"encoding/json"
	"net/http"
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
	lead := seedUser(t, store, "shift-lead", "@assigned-servers-only", "")
	newMember := seedUser(t, store, "teammate", "@assigned-servers-only", "")
	for _, name := range []string{"arena", "sibling"} {
		obj := fleetObject("GameServer", ns, name, "server-"+name)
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
	call("POST", "/servers/sibling/access/members/preview", invite, 403)
	invite["grants"] = []any{grant("server.view"), grant("power.stop")}
	call("POST", path+"/preview", invite, 403)
	invite["grants"] = []any{grant("server.view"), grant("power.restart")}
	var preview struct{ Preview string }
	if err := json.Unmarshal([]byte(call("POST", path+"/preview", invite, 200)), &preview); err != nil || preview.Preview == "" {
		t.Fatal("missing assignment preview", err)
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
}
