package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAccountEnrollment(t *testing.T) {
	accountEnrollmentCases(t, newTestStore(t))
}

// Exercise account-only and combined invitations through the authenticated
// routes, followed by the same public endpoint a recipient's browser uses.
func accountEnrollmentCases(t *testing.T, store *db.Store) {
	ctx := t.Context()
	t.Setenv("GAMEPLANE_INVITE_PUBLIC_URL", "https://panel.example.test")
	t.Setenv("GAMEPLANE_INVITE_SMTP_HOST", "")
	rt := &access.Runtime{Store: store, Registry: bindingTestRegistry()}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	auditor := audit.New(store)
	router := chi.NewRouter()
	router.Use(sessions.Authenticate)
	router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountUsers(router, store, sessions, rt.Registry, auditor)
	MountServerMembers(router, store, auditor)
	MountAccessReview(router, store, auditor, rt.Registry, "")
	MountResources(router, rt.Registry, store)
	MountLifecycle(router, rt.Registry)
	public := AcceptMemberInvitation(rt, auth.NewRegistry(store, nil, nil, "", nil))
	seedRole(t, store, "onboarding", "users:invite", "users:lookup", "users:profile:read", "users:assignRole", "roles:read")
	seedRole(t, store, "account-reader", "users:lookup")
	type login struct {
		cookie, csrf string
	}
	newLogin := func(name, role string) login {
		t.Helper()
		id := seedUserContext(ctx, t, store, name, role, "strong-inviter-password")
		pgBindContext(ctx, t, store, id, role)
		cookie, csrf, err := sessions.Create(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return login{cookie, csrf}
	}
	admin, lead, peer := newLogin("general-admin", "admin"), newLogin("lead", "onboarding"), newLogin("peer", "onboarding")
	actor := lead
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, path string, body any, want int) []byte {
		t.Helper()
		var payload []byte
		if body != nil {
			var err error
			payload, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		var h http.Handler = router
		if path == "/auth/accept-invitation" {
			h = public
		} else {
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: actor.cookie})
			req.Header.Set("X-Gameplane-CSRF", actor.csrf)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, rec.Code, want)
		}
		if strings.Contains(rec.Body.String(), "#invite=") && (method != http.MethodPost || rec.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("setup link disclosed on %s %s without private delivery", method, path)
		}
		return rec.Body.Bytes()
	}
	options := func(manual, email bool) {
		t.Helper()
		data := call("GET", "/users/invitations/options", nil, http.StatusOK)
		var got map[string]bool
		if err := json.Unmarshal(data, &got); err != nil || len(got) != 2 || got["setupLinks"] != manual || got["emailInvites"] != email {
			t.Fatalf("unexpected delivery options %s", data)
		}
	}
	created := func(data []byte, status string) memberEnrollment {
		t.Helper()
		var response struct {
			ID      int64
			Account memberEnrollment
		}
		if err := json.Unmarshal(data, &response); err != nil || response.ID <= 0 || response.ID != response.Account.UserID ||
			response.Account.Status != status || (response.Account.SetupURL != "") != (status == "manual") {
			t.Fatalf("invalid %s enrollment response: %v", status, err)
		}
		return response.Account
	}
	const password = "new-account-password"
	accept := func(token string, want int) {
		t.Helper()
		call("POST", "/auth/accept-invitation", map[string]string{"token": token, "password": password}, want)
	}
	const origin = "https://panel.example.test/login#invite="
	tokenFor := func(e memberEnrollment) string {
		t.Helper()
		token := strings.TrimPrefix(e.SetupURL, origin)
		if e.Status != "manual" || len(token) != 43 || token == e.SetupURL {
			t.Fatal("expected a one-time HTTPS setup link")
		}
		var digest string
		var expires int64
		if err := store.DB.QueryRowContext(ctx, "SELECT token_hash, expires_at FROM member_account_invitations WHERE user_id=?", e.UserID).Scan(&digest, &expires); err != nil ||
			digest != inviteDigest(token) || expires <= time.Now().Unix() || expires > time.Now().Add(time.Hour).Unix() {
			t.Fatalf("missing digest or invalid expiry: %v", err)
		}
		return token
	}
	renew := func(id int64, want int) memberEnrollment {
		t.Helper()
		data := call("POST", "/users/"+strconv.FormatInt(id, 10)+"/invitation", nil, want)
		var result memberEnrollment
		if want == http.StatusOK {
			if err := json.Unmarshal(data, &result); err != nil || result.UserID != id {
				t.Fatalf("renewal changed recipient: %v", err)
			}
		}
		return result
	}
	options(false, false)
	account := createUserReq{Username: "invited-admin", Role: "admin"}
	call("POST", "/users", account, http.StatusForbidden)
	account = createUserReq{Username: "new-user", Role: "account-reader"}
	initial := created(call("POST", "/users", account, http.StatusOK), "pending")
	id, path := initial.UserID, "/users/"+strconv.FormatInt(initial.UserID, 10)
	renew(id, http.StatusForbidden)
	exec("INSERT INTO role_permissions(role_name,permission) VALUES ('onboarding','users:create')")
	options(true, false)
	actor = peer
	renew(id, http.StatusForbidden)
	if bytes.Contains(call("GET", path+"/profile", nil, http.StatusOK), []byte("enrollment")) {
		t.Fatal("unrelated operator learned how the account was invited")
	}
	actor = lead
	if !bytes.Contains(call("GET", path+"/profile", nil, http.StatusOK), []byte(`"enrollment":"manual"`)) {
		t.Fatal("issuer cannot discover the available renewal")
	}
	first, second := tokenFor(renew(id, http.StatusOK)), tokenFor(renew(id, http.StatusOK))
	if first == second {
		t.Fatal("manual renewal reused the previous credential")
	}
	accept(first, http.StatusForbidden)
	exec("UPDATE member_account_invitations SET expires_at=0 WHERE user_id=?", id)
	accept(second, http.StatusForbidden)
	token := tokenFor(renew(id, http.StatusOK))
	// The original issuer must retain the authority to grant the selected role.
	exec(`INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,primary_role,targets)
		SELECT id,(SELECT id FROM users WHERE username='general-admin'),'','','',COALESCE(email,''),session_epoch,role,'[]'
		FROM users WHERE username='lead'`)
	accept(token, http.StatusForbidden)
	exec("DELETE FROM member_account_invitations WHERE user_id=(SELECT id FROM users WHERE username='lead')")
	exec("INSERT INTO role_permissions(role_name,permission) VALUES ('account-reader','users:manage')")
	accept(token, http.StatusForbidden)
	renew(id, http.StatusForbidden)
	exec("DELETE FROM role_permissions WHERE role_name='account-reader' AND permission='users:manage'")
	actor = admin
	for _, endpoint := range []string{"/users", "/access/people/" + strconv.FormatInt(id, 10)} {
		if !bytes.Contains(call("GET", endpoint, nil, http.StatusOK), []byte(`"enrollment":"manual"`)) {
			t.Fatalf("missing renewal marker from %s", endpoint)
		}
	}
	call("POST", path+"/reset-password", map[string]string{"password": password}, http.StatusForbidden)
	for _, field := range []struct{ key, changed, original string }{
		{"role", "admin", account.Role}, {"email", "other@example.test", ""},
	} {
		call("PATCH", path, map[string]string{field.key: field.changed}, http.StatusOK)
		accept(token, http.StatusForbidden)
		renew(id, http.StatusForbidden)
		call("PATCH", path, map[string]string{field.key: field.original}, http.StatusOK)
		accept(token, http.StatusForbidden)
		token = tokenFor(renew(id, http.StatusOK))
	}
	accept(token, http.StatusNoContent)
	accept(token, http.StatusForbidden)
	renew(id, http.StatusForbidden)
	var hash, role string
	if err := store.DB.QueryRowContext(ctx, "SELECT pw_hash,role FROM users WHERE id=?", id).Scan(&hash, &role); err != nil || role != account.Role {
		t.Fatalf("activation changed the primary role: %v", err)
	}
	if ok, err := auth.VerifyPassword(ctx, password, hash); err != nil || !ok {
		t.Fatalf("initial password did not verify: %v", err)
	}
	if bytes.Contains(call("GET", path+"/profile", nil, http.StatusOK), []byte("enrollment")) || sessionCount(t, store, id) != 0 {
		t.Fatal("activation kept an enrollment or signed in the user")
	}
	disabled := created(call("POST", "/users", createUserReq{Username: "disable-me", Role: assignedServersOnly}, http.StatusOK), "manual")
	disabledPath := "/users/" + strconv.FormatInt(disabled.UserID, 10)
	disabledToken := tokenFor(disabled)
	call("POST", disabledPath+"/disable", nil, http.StatusNoContent)
	renew(disabled.UserID, http.StatusForbidden)
	call("POST", disabledPath+"/enable", nil, http.StatusNoContent)
	accept(disabledToken, http.StatusForbidden)

	// Neither a missing relay nor a failed delivery may expose someone
	// else's credential to the inviter. Failed email remains retryable.
	t.Setenv("GAMEPLANE_INVITE_SMTP_FROM", "panel@example.test")
	t.Setenv("GAMEPLANE_INVITE_SMTP_PORT", "587")
	t.Setenv("GAMEPLANE_INVITE_SMTP_TLS", "starttls")
	account = createUserReq{Username: "new-email", Role: assignedServersOnly, Email: "new@example.test"}
	call("POST", "/users", account, http.StatusForbidden)
	t.Setenv("GAMEPLANE_INVITE_SMTP_HOST", "0.0.0.0") // rejected by the network guard
	// A manual invitation can wait for local setup. It must have no token
	// until configuration permits initial credential issuance and an
	// authorized reviewer actually requests a new link.
	exec(`INSERT INTO config(key,value) VALUES ('auth','{"providers":[{"kind":"local","name":"local","enabled":false}]}')`)
	options(false, false)
	waiting := created(call("POST", "/users", createUserReq{Username: "manual-pending", Role: assignedServersOnly}, http.StatusOK), "pending")
	renew(waiting.UserID, http.StatusForbidden)
	call("POST", "/users", account, http.StatusForbidden)
	var empty bool
	if err := store.DB.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM member_account_invitations i JOIN users u ON u.id=i.user_id
		WHERE i.user_id=? AND i.token_hash IS NULL AND i.expires_at=0 AND u.pw_hash IS NULL)
		AND NOT EXISTS(SELECT 1 FROM users WHERE username=?)`, waiting.UserID, account.Username).Scan(&empty); err != nil || !empty {
		t.Fatalf("disabled setup persisted an email invitation or credential: %v", err)
	}
	exec("DELETE FROM config WHERE key='auth'")
	firstLink := tokenFor(renew(waiting.UserID, http.StatusOK))
	exec("UPDATE member_account_invitations SET expires_at=? WHERE user_id=?", time.Now().Unix(), waiting.UserID)
	accept(firstLink, http.StatusForbidden)
	freshLink := tokenFor(renew(waiting.UserID, http.StatusOK))
	accept(firstLink, http.StatusForbidden)
	accept(freshLink, http.StatusNoContent)
	accept(freshLink, http.StatusForbidden)
	options(true, true)
	emailed := created(call("POST", "/users", account, http.StatusOK), "emailFailed")
	if retry := renew(emailed.UserID, http.StatusOK); retry.SetupURL != "" || retry.Status != "emailFailed" {
		t.Fatal("email retry disclosed a credential")
	}
	exec("UPDATE member_account_invitations SET delivered=1 WHERE user_id=?", emailed.UserID)
	if waiting := renew(emailed.UserID, http.StatusOK); waiting.SetupURL != "" || waiting.Status != "emailed" {
		t.Fatal("delivered email was resent or exposed")
	}
	// Commit two server grants atomically. Neither an unreviewed third grant
	// nor a replacement in either cluster may be activated with this token.
	const ns = scope.DefaultNamespace
	addServer := func(cluster, game, name, uid string) {
		t.Helper()
		client, _ := rt.Registry.Get(cluster)
		server := fleetObject("GameServer", ns, name, uid)
		server.SetResourceVersion("1")
		server.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": game}}
		if _, err := client.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for cluster, game := range map[string]string{"local": "cs2", "remote": "valheim"} {
		client, _ := rt.Registry.Get(cluster)
		tmpl := fleetObject("GameTemplate", "", game, "installed-"+game)
		tmpl.Object["spec"] = map[string]any{"image": game + ":test"}
		if _, err := client.Dynamic.Resource(kube.GVRs["templates"]).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		addServer(cluster, game, "shared", cluster+"-uid")
	}
	addServer("local", "cs2", "unselected", "unselected-uid")
	selections := []invitationTarget{
		{Cluster: "local", Namespace: ns, Name: "shared", UID: "local-uid",
			DirectAssignment: access.DirectAssignment{Grants: []sa.Grant{{Action: "server.view"}, {Action: "power.restart"}}}},
		{Cluster: "remote", Namespace: ns, Name: "shared", UID: "remote-uid",
			DirectAssignment: access.DirectAssignment{RoleIDs: []string{sa.Viewer}}},
	}
	body := invitationRequest{Account: json.RawMessage(`{"username":"combined","role":"@assigned-servers-only"}`), Targets: selections}
	const invite = "/users/invitations"
	exec(`INSERT INTO config(key,value) VALUES ('auth','{"providers":[{"name":"local","kind":"local","enabled":false}]}')`)
	deferred := invitationRequest{Account: json.RawMessage(`{"username":"combined-pending","role":"@assigned-servers-only"}`), Targets: selections}
	var deferredReview struct{ Preview string }
	if err := json.Unmarshal(call("POST", invite+"/preview", deferred, http.StatusOK), &deferredReview); err != nil || deferredReview.Preview == "" {
		t.Fatalf("pending invitations need a real review: %v", err)
	}
	deferred.Preview = deferredReview.Preview
	pending := created(call("POST", invite, deferred, http.StatusOK), "pending")
	renew(pending.UserID, http.StatusForbidden)
	deferred.Account = json.RawMessage(`{"username":"combined-email","role":"@assigned-servers-only","email":"email@example.test"}`)
	call("POST", invite+"/preview", deferred, http.StatusForbidden)
	exec("DELETE FROM config WHERE key='auth'")
	accept(tokenFor(renew(pending.UserID, http.StatusOK)), http.StatusNoContent)
	data := call("POST", invite+"/preview", body, http.StatusOK)
	var review struct {
		Preview string
		Targets []invitationImpact
	}
	if err := json.Unmarshal(data, &review); err != nil || review.Preview == "" || len(review.Targets) != len(selections) || bytes.Contains(data, []byte("setupUrl")) {
		t.Fatalf("invalid combined preview: %v", err)
	}
	body.Preview = review.Preview
	combined := created(call("POST", invite, body, http.StatusOK), "manual")
	token = tokenFor(combined)
	for i, target := range selections {
		srv, err := rt.Resolve(ctx, target.Cluster, ns, target.Name)
		if err != nil || srv.Target.Template == "" || srv.Target.UID != target.UID || review.Targets[i].UID != target.UID {
			t.Fatalf("unverified preview target %s: %v", target.UID, err)
		}
		policy, err := access.Load(ctx, store, combined.UserID, srv.Target)
		if err != nil {
			t.Fatal(err)
		}
		gates := srv.Gates(auth.WithUser(ctx, &auth.User{ID: combined.UserID}))
		wantSource := "direct-role"
		if len(target.Grants) > 0 {
			wantSource = "direct-grant"
		}
		view := false
		for _, delta := range review.Targets[i].Decisions {
			d := delta.After
			if d.Request.Action != "server.view" {
				continue
			}
			if delta.Before.Status != access.Denied || d.Status != access.Permitted || len(d.Grants) != 1 || d.Grants[0].Kind != wantSource {
				t.Fatalf("wrong membership preview for %s: %+v", target.UID, delta)
			}
			if policy.Decide(d.Request, gates).Status != access.Denied {
				t.Fatalf("pending invitation granted access to %s", target.UID)
			}
			view = true
		}
		if !view {
			t.Fatalf("missing membership preview for %s", target.UID)
		}
	}
	exec(`INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'reg','ns','extra','local',?,'extra','[{"action":"server.view"}]')`, combined.UserID, ns)
	accept(token, http.StatusForbidden)
	renew(combined.UserID, http.StatusForbidden)
	exec("DELETE FROM server_access_memberships WHERE user_id=? AND server_uid='extra'", combined.UserID)
	remote, _ := rt.Registry.Get("remote")
	servers := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	replace := func(uid string) {
		t.Helper()
		if err := servers.Delete(ctx, "shared", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		addServer("remote", "valheim", "shared", uid)
	}
	replace("replacement")
	accept(token, http.StatusForbidden)
	renew(combined.UserID, http.StatusForbidden)
	replace("remote-uid")
	accept(token, http.StatusNoContent)
	accept(token, http.StatusForbidden)
	addServer("local", "cs2", "future", "future-uid")
	cookie, csrf, err := sessions.Create(ctx, combined.UserID)
	if err != nil {
		t.Fatal(err)
	}
	actor = login{cookie, csrf}
	call("GET", "/servers/shared", nil, http.StatusOK)
	call("GET", "/servers/shared?cluster=remote", nil, http.StatusOK)
	call("POST", "/servers/shared:restart", nil, http.StatusAccepted)
	call("POST", "/servers/shared:restart?cluster=remote", nil, http.StatusForbidden)
	call("POST", "/servers/shared:stop", nil, http.StatusForbidden)
	call("GET", "/servers/unselected", nil, http.StatusNotFound)
	call("GET", "/servers/future", nil, http.StatusNotFound)

	// Removing an inviter must not activate the recipient or let another
	// delegate renew the link. A primary administrator rechecks all access.
	actor = lead
	orphan := created(call("POST", "/users", createUserReq{Username: "pending-orphan", Role: "account-reader"}, http.StatusOK), "manual")
	stale := tokenFor(orphan)
	var issuer int64
	if err := store.DB.QueryRowContext(ctx, "SELECT issuer_id FROM member_account_invitations WHERE user_id=?", orphan.UserID).Scan(&issuer); err != nil {
		t.Fatal(err)
	}
	actor = admin
	call("DELETE", "/users/"+strconv.FormatInt(issuer, 10), nil, http.StatusNoContent)
	accept(stale, http.StatusForbidden)
	var kept bool
	if err := store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM member_account_invitations i JOIN users u ON i.user_id=u.id
		WHERE i.user_id=? AND i.issuer_id IS NULL AND i.token_hash IS NULL AND i.token_issuer_id IS NULL AND i.expires_at=0
		AND i.targets='[]' AND i.primary_role='account-reader' AND u.pw_hash IS NULL AND u.role=i.primary_role)`, orphan.UserID).Scan(&kept); err != nil || !kept {
		t.Fatalf("issuer deletion lost pending state or retained a credential: %v", err)
	}
	if grants, err := auth.LoadPrimaryPerms(ctx, store.DB, orphan.UserID); err != nil || len(grants) != 0 {
		t.Fatalf("pending recipient gained authority after issuer deletion: %v", err)
	}
	orphanPath := "/users/" + strconv.FormatInt(orphan.UserID, 10) + "/profile"
	actor = peer
	renew(orphan.UserID, http.StatusForbidden)
	if bytes.Contains(call("GET", orphanPath, nil, http.StatusOK), []byte("enrollment")) {
		t.Fatal("unrelated delegate discovered orphaned delivery options")
	}
	actor = admin
	if !bytes.Contains(call("GET", orphanPath, nil, http.StatusOK), []byte(`"enrollment":"manual"`)) {
		t.Fatal("primary administrator cannot discover pending recovery")
	}
	exec(`INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'reg','ns','extra','local',?,'extra','[{"action":"server.view"}]')`, orphan.UserID, ns)
	renew(orphan.UserID, http.StatusForbidden)
	exec("DELETE FROM server_access_memberships WHERE user_id=?", orphan.UserID)
	rescued := tokenFor(renew(orphan.UserID, http.StatusOK))
	accept(stale, http.StatusForbidden)
	accept(rescued, http.StatusNoContent)
	accept(rescued, http.StatusForbidden)
	if grants, err := auth.LoadPrimaryPerms(ctx, store.DB, orphan.UserID); err != nil || !(&auth.User{Perms: grants}).Can("users:lookup", false, "local", "") {
		t.Fatalf("activated account lost the reviewed role: %v", err)
	}
}
