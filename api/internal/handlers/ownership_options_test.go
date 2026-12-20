package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestTransferOptionsAreEligibleAndScopedToOwnerAndDirectory(t *testing.T) {
	ctx := t.Context()
	const ns = scope.DefaultNamespace
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "transfer-actor", "servers:read", "users:list")
	owner := seedUser(t, store, "owner", "transfer-actor", "owner-password")
	pgBind(t, store, owner, "transfer-actor")
	admin := bindingTestAdmin(t, store)
	other := seedUser(t, store, "reader", "transfer-actor", "")
	pgBind(t, store, other, "transfer-actor")
	active := seedUser(t, store, "local", assignedServersOnly, "local-password")
	pending := seedUser(t, store, "pending", assignedServersOnly, "has-password")
	suspended := seedUser(t, store, "suspended", assignedServersOnly, "suspended-password")
	linked := seedUser(t, store, "linked", assignedServersOnly, "")
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE users SET suspended=1 WHERE id=?", suspended)
	exec("INSERT INTO member_account_invitations(user_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES(?,'','','','',0)", pending)
	exec("INSERT INTO oidc_links(user_id,issuer,subject,email) VALUES (?,'https://login.example','player',''),(?,'https://login.example','local','')", linked, active)
	ownerID := strconv.FormatInt(owner, 10)
	for _, cl := range []string{scope.DefaultCluster, "remote"} {
		k, _ := reg.Get(cl)
		server := fleetObject("GameServer", ns, "arena", cl+"-uid")
		server.SetAnnotations(map[string]string{ownerIDAnnotation: ownerID})
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	sessions := auth.NewSessionStore(store)
	router := chi.NewRouter()
	router.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountOwnership(router, reg, store)
	call := func(actor int64, cl, uid, extra string, status int, ids ...int64) {
		t.Helper()
		cookie, _, err := sessions.Create(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/arena/access/transfer-options?namespace="+ns+"&cluster="+cl+extra, nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-Server-UID", uid)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("actor %d %s got %d %s, want %d", actor, extra, w.Code, w.Body, status)
		}
		if status != 200 {
			return
		}
		var rows []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || rows == nil || len(rows) != len(ids) {
			t.Fatalf("choices: %s, want IDs %v", w.Body, ids)
		}
		for i, id := range ids {
			row := rows[i]
			if len(row) != 2 || row["id"] != float64(id) || row["username"] != map[int64]string{active: "local", linked: "linked"}[id] {
				t.Fatalf("unexpected recipient or profile leaked: %s", w.Body)
			}
		}
	}
	call(other, "local", "local-uid", "", 403)
	call(owner, "remote", "local-uid", "", 409)
	call(owner, "remote", "remote-uid", "", 200, active)
	call(owner, "local", "local-uid", "&username=local", 403)
	call(admin, "remote", "remote-uid", "", 200, active)
	store.HelmOIDCIssuer = "https://login.example"
	call(owner, "local", "local-uid", "", 200, active, linked)
	exec("DELETE FROM role_permissions WHERE role_name='transfer-actor' AND permission='users:list'")
	call(owner, "local", "local-uid", "", 403)
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('transfer-actor','users:lookup')")
	call(owner, "local", "local-uid", "", 403)
	call(owner, "remote", "remote-uid", "&username=linked", 200, linked)
	call(owner, "remote", "remote-uid", "&username=linked&username=local", 400)
	call(owner, "remote", "remote-uid", "&username=", 400)
	for _, name := range []string{"owner", "pending", "missing", "suspended", "reader", "lin"} {
		call(owner, "remote", "remote-uid", "&username="+name, 200)
	}
	store.HelmOIDCIssuer = ""
	call(owner, "remote", "remote-uid", "&username=linked", 200)
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('transfer-actor','users:read')")
	call(owner, "local", "local-uid", "", 200, active)
	exec("UPDATE users SET suspended=1 WHERE id=?", active)
	call(owner, "local", "local-uid", "", 200)
	if err := blockContentAction(ctx, &access.Runtime{Store: store}, owner, "server.view"); err != nil {
		t.Fatal(err)
	}
	// A same-name replacement keeps a stale Block on hold until review.
	call(owner, "local", "local-uid", "", 404)
	exec("UPDATE access_blocks SET server_name='sibling' WHERE subject_user=?", owner)
	call(owner, "local", "local-uid", "", 200)
	exec("UPDATE access_blocks SET server_name='arena',server_uid='local-uid' WHERE subject_user=?", owner)
	call(owner, "local", "local-uid", "", 404)
	call(owner, "remote", "remote-uid", "", 200)
}
