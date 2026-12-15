package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestPrepareMemberAccountAndAcceptOneTimeInvitation(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAMEPLANE_INVITE_PUBLIC_URL", "https://panel.example.test")
	store := newTestStore(t)
	admin := bindingTestAdmin(t, store)
	seedRole(t, store, "member-inviter", "users:lookup", "users:invite")
	lead := seedUser(t, store, "shift-lead", "member-inviter", "")
	pgBind(t, store, lead, "member-inviter")
	ns := scope.DefaultNamespace
	target := access.Target{Cluster: "local", RegistrationUID: "local-generation", Namespace: ns, NamespaceUID: "uid-" + ns, Name: "arena", UID: "arena-uid"}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,?,?,'arena-uid','local',?,'arena','[{"action":"server.view"},{"action":"members.view"},{"action":"members.invite"}]')`, lead, target.RegistrationUID, target.NamespaceUID, ns); err != nil {
		t.Fatal(err)
	}
	actor := lead
	rt := &access.Runtime{Store: store, Registry: bindingTestRegistry()}
	local := rt.Registry.Default().Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	arena := fleetObject("GameServer", ns, target.Name, target.UID)
	if _, err := local.Create(ctx, arena, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			perms, err := auth.LoadPrimaryPerms(req.Context(), store.DB, actor)
			if err != nil {
				t.Fatal(err)
			}
			reqCtx := auth.WithUser(access.WithRuntime(req.Context(), rt), &auth.User{ID: actor, Perms: perms})
			reqCtx = access.WithBinding(reqCtx, access.Binding{Server: access.Server{Target: target, Object: &unstructured.Unstructured{}}})
			next.ServeHTTP(w, req.WithContext(reqCtx))
		})
	})
	MountServerMembers(r, store, audit.New(store))
	public := AcceptMemberInvitation(rt, auth.NewRegistry(store, nil, nil, "", nil))
	call := func(handler http.Handler, path, uid string, body any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Gameplane-Server-UID", uid)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s: got %d, want %d", path, out.Code, want)
		}
		return out.Body.Bytes()
	}
	count := func(query string, id any, want int) {
		t.Helper()
		var n int
		if err := store.DB.QueryRowContext(ctx, query, id).Scan(&n); err != nil || n != want {
			t.Fatalf("expected %d rows, got %d (%v)", want, n, err)
		}
	}
	const path = "/servers/arena/access/members"
	body := map[string]any{"operation": "invite", "subject": "new-player", "grants": []map[string]string{{"action": "server.view"}}}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"role":null}`),
		json.RawMessage(`{"role":""}`),
		json.RawMessage(`{"role":"viewer"}`),
		json.RawMessage(`{"role":"admin"}`),
		json.RawMessage(`{"role":"viewer","role":"@assigned-servers-only"}`),
		json.RawMessage(`{"role":"admin","Role":"@assigned-servers-only"}`),
		json.RawMessage(`{"role":"@assigned-servers-only","email":"Player <player@example.com>"}`),
		json.RawMessage(`{"role":"@assigned-servers-only","email":"one@example.com,two@example.com"}`),
		json.RawMessage(`{"role":"@assigned-servers-only","email":"player@example.com\r\n"}`),
	} {
		body["newAccount"] = invalid
		call(r, path+"/preview", target.UID, body, http.StatusBadRequest)
		call(r, path, target.UID, body, http.StatusBadRequest)
	}
	count("SELECT COUNT(*) FROM users WHERE username=?", "new-player", 0)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE issuer_id=?", lead, 0)
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly}
	// Use a concrete, transferable grant. A denied proposal must roll back
	// even the new pending account.
	body["grants"] = []map[string]string{{"action": "power.stop"}}
	call(r, path+"/preview", target.UID, body, 403)
	count("SELECT COUNT(*) FROM users WHERE username=?", "new-player", 0)
	body["grants"] = []map[string]string{{"action": "server.view"}}
	call(r, path+"/preview", "replaced", body, 409)
	var review struct {
		Account memberEnrollment
		Preview string
	}
	preview := func() {
		t.Helper()
		review.Account = memberEnrollment{}
		if err := json.Unmarshal(call(r, path+"/preview", target.UID, body, 200), &review); err != nil || review.Preview == "" {
			t.Fatal("missing preview", err)
		}
	}
	confirm := func(want int) memberEnrollment {
		t.Helper()
		body["preview"] = review.Preview
		defer delete(body, "preview")
		data := call(r, path, target.UID, body, want)
		var result struct{ Account memberEnrollment }
		if want == 200 {
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result.Account
	}
	preview()
	if review.Account.Status != "new" || review.Account.UserID != 0 || review.Account.SetupURL != "" {
		t.Fatal("preview issued a credential or account ID")
	}
	count("SELECT COUNT(*) FROM users WHERE username=?", "new-player", 0)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE issuer_id=?", lead, 0)
	body["subject"] = "changed-player"
	confirm(409)
	count("SELECT COUNT(*) FROM users WHERE username=?", "changed-player", 0)
	body["subject"] = "new-player"
	account := confirm(200)
	if account.Status != "pending" || account.SetupURL != "" || account.UserID == 0 {
		t.Fatal("invite-only operator received a credential or failed to create the account")
	}
	id := account.UserID
	count("SELECT COUNT(*) FROM users WHERE id=? AND role='@assigned-servers-only' AND pw_hash IS NULL", id, 1)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?", id, 1)
	renewPath := path + "/" + strconv.FormatInt(id, 10) + "/invitation"
	// Even an issuer allowed to create passwords on this server may not take
	// over an account that has since received access elsewhere.
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES ('member-inviter','users:create')"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace)
		VALUES('invitation-hold','supplemental',?,'local','*')`, id); err != nil {
		t.Fatal(err)
	}
	call(r, renewPath, target.UID, nil, http.StatusForbidden)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE user_id=? AND token_hash IS NOT NULL", id, 0)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM access_reset_review WHERE id='invitation-hold'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'reg','ns','second-uid','local',?,'second','[{"action":"server.view"}]')`, id, ns); err != nil {
		t.Fatal(err)
	}
	call(r, renewPath, target.UID, nil, 403)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE user_id=? AND token_hash IS NOT NULL", id, 0)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM server_access_memberships WHERE user_id=? AND server_uid='second-uid'", id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid) VALUES (?,'viewer','remote','*','workload','reg-2')", id); err != nil {
		t.Fatal(err)
	}
	call(r, renewPath, target.UID, nil, 403)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM user_role_bindings WHERE user_id=? AND binding_kind='workload'", id); err != nil {
		t.Fatal(err)
	}
	call(r, renewPath, target.UID, nil, 200)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='member-inviter' AND permission='users:create'"); err != nil {
		t.Fatal(err)
	}
	actor = admin
	call(r, renewPath, "replaced", nil, 409)
	renew := func() memberEnrollment {
		t.Helper()
		var renewal memberEnrollment
		if err := json.Unmarshal(call(r, renewPath, target.UID, nil, 200), &renewal); err != nil {
			t.Fatal(err)
		}
		return renewal
	}
	const link = "https://panel.example.test/login#invite="
	renewed := renew()
	token := strings.TrimPrefix(renewed.SetupURL, link)
	if len(token) != 43 || renewed.UserID != id || renewed.Status != "manual" {
		t.Fatal("new manual link was not bound to the original pending account")
	}
	second := strings.TrimPrefix(renew().SetupURL, link)
	if second == token || len(second) != 43 {
		t.Fatal("reissued setup link did not rotate")
	}
	const password = "local-player-passphrase"
	accept := func(secret string, want int) {
		t.Helper()
		call(public, "/auth/accept-invitation", "", map[string]string{"token": secret, "password": password}, want)
	}
	accept(token, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET expires_at=0 WHERE user_id=?", id); err != nil {
		t.Fatal(err)
	}
	accept(second, 403)
	final := strings.TrimPrefix(renew().SetupURL, link)
	// Simulate an invitation left behind by an older SQLite account deletion.
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET issuer_id=0 WHERE user_id=?", id); err != nil {
		t.Fatal(err)
	}
	accept(final, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET issuer_id=? WHERE user_id=?", lead, id); err != nil {
		t.Fatal(err)
	}
	accept(final, 204)
	accept(final, 403)
	call(r, renewPath, target.UID, nil, 404)
	var hash string
	if err := store.DB.QueryRowContext(ctx, "SELECT pw_hash FROM users WHERE id=?", id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if ok, err := auth.VerifyPassword(ctx, password, hash); err != nil || !ok {
		t.Fatal("submitted initial password was not installed", err)
	}
	body["subject"] = "manual-player"
	preview()
	if review.Account.Status != "new" || review.Account.SetupURL != "" {
		t.Fatal("manual setup link was issued during preview")
	}
	account = confirm(200)
	if account.Status != "manual" || !strings.HasPrefix(account.SetupURL, link) {
		t.Fatalf("manual setup link missing after confirmation: %+v", account)
	}

	body["subject"] = "raced-player"
	preview()
	raced := seedUser(t, store, "raced-player", assignedServersOnly, "")
	confirm(409)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?", raced, 0)

	// An email-only inviter can provision a pending account and safely retry
	// The network guard rejects the unspecified address before dialing.
	t.Setenv("GAMEPLANE_INVITE_SMTP_HOST", "0.0.0.0")
	t.Setenv("GAMEPLANE_INVITE_SMTP_PORT", "587")
	t.Setenv("GAMEPLANE_INVITE_SMTP_FROM", "panel@example.test")
	t.Setenv("GAMEPLANE_INVITE_SMTP_TLS", "none")
	actor = lead
	body["subject"] = "email-player"
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly, Email: "player@example.test"}
	call(r, path+"/preview", target.UID, body, 403)
	t.Setenv("GAMEPLANE_INVITE_SMTP_TLS", "starttls")
	preview()
	count("SELECT COUNT(*) FROM users WHERE username=?", "email-player", 0)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE email=?", "player@example.test", 0)
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly, Email: "wrong@example.test"}
	confirm(409)
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly, Email: "player@example.test"}
	account = confirm(200)
	emailID := account.UserID
	if account.Status != "emailFailed" || account.SetupURL != "" || emailID == 0 {
		t.Fatal("failed mail exposed a setup link or an incorrect delivery status")
	}
	renewPath = path + "/" + strconv.FormatInt(emailID, 10) + "/invitation"
	renewed = renew()
	if renewed.UserID != emailID || renewed.Status != "emailFailed" || renewed.SetupURL != "" {
		t.Fatal("email retry changed the recipient or returned the secret")
	}
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly, Email: "wrong@example.test"}
	call(r, path+"/preview", target.UID, body, 409)
	body["subject"] = "shift-lead"
	call(r, path+"/preview", target.UID, body, 409)
	count("SELECT COUNT(*) FROM users WHERE id=? AND email='player@example.test' AND pw_hash IS NULL", emailID, 1)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?", emailID, 1)
	// Model a still-valid emailed token, including an assignment made outside
	// the panel that bypassed the normal link invalidation on grant changes.
	emailToken := strings.Repeat("e", 43)
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET token_hash=? WHERE user_id=?", inviteDigest(emailToken), emailID); err != nil {
		t.Fatal(err)
	}
	checkRefused := func() {
		t.Helper()
		call(r, renewPath, target.UID, nil, http.StatusForbidden)
		accept(emailToken, http.StatusForbidden)
		count("SELECT COUNT(*) FROM users WHERE id=? AND pw_hash IS NULL", emailID, 1)
		count("SELECT COUNT(*) FROM member_account_invitations WHERE token_hash=?", inviteDigest(emailToken), 1)
	}
	// Renewal and public acceptance must agree on the exact pending
	// account, primary binding and explicit direct assignment. These are
	// independent changes, each with the original token still in place.
	for _, change := range []struct{ apply, restore string }{
		{"UPDATE users SET suspended=1 WHERE id=?", "UPDATE users SET suspended=0 WHERE id=?"},
		{"UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", "UPDATE users SET session_epoch=session_epoch-1 WHERE id=?"},
		{"UPDATE users SET role_source='sso_pending' WHERE id=?", "UPDATE users SET role_source='manual' WHERE id=?"},
		{"UPDATE users SET role='viewer' WHERE id=?", "UPDATE users SET role='@assigned-servers-only' WHERE id=?"},
		{"UPDATE users SET email='changed@example.test' WHERE id=?", "UPDATE users SET email='player@example.test' WHERE id=?"},
		{"UPDATE user_role_bindings SET role_name='viewer' WHERE user_id=?", "UPDATE user_role_bindings SET role_name='@assigned-servers-only' WHERE user_id=?"},
		{"UPDATE server_access_memberships SET grants='[]' WHERE user_id=?", `UPDATE server_access_memberships SET grants='[{"action":"server.view"}]' WHERE user_id=?`},
		{"INSERT INTO oidc_links(user_id,issuer,subject,email) VALUES (?,'https://login.example','player','')", "DELETE FROM oidc_links WHERE user_id=?"},
	} {
		if _, err := store.DB.ExecContext(ctx, change.apply, emailID); err != nil {
			t.Fatal(err)
		}
		checkRefused()
		if _, err := store.DB.ExecContext(ctx, change.restore, emailID); err != nil {
			t.Fatal(err)
		}
	}
	actor = admin
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", lead); err != nil {
		t.Fatal(err)
	}
	checkRefused()
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=0 WHERE id=?", lead); err != nil {
		t.Fatal(err)
	}
	actor = lead
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO config(key,value) VALUES ('auth','{"providers":[{"kind":"local","enabled":false}]}')`); err != nil {
		t.Fatal(err)
	}
	checkRefused()
	actor = admin
	body["subject"] = "pending-player"
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly}
	preview()
	waiting := confirm(200)
	if waiting.Status != "pending" || waiting.SetupURL != "" || waiting.UserID == 0 {
		t.Fatal("disabled local setup must leave a manual invitation pending")
	}
	count("SELECT COUNT(*) FROM member_account_invitations WHERE user_id=? AND token_hash IS NULL AND expires_at=0", waiting.UserID, 1)
	pendingPath := path + "/" + strconv.FormatInt(waiting.UserID, 10) + "/invitation"
	call(r, pendingPath, target.UID, nil, http.StatusForbidden)
	body["subject"] = "disabled-email"
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly, Email: "disabled@example.test"}
	call(r, path+"/preview", target.UID, body, http.StatusForbidden)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM config WHERE key='auth'"); err != nil {
		t.Fatal(err)
	}
	var issued memberEnrollment
	if err := json.Unmarshal(call(r, pendingPath, target.UID, nil, 200), &issued); err != nil || issued.Status != "manual" || issued.UserID != waiting.UserID {
		t.Fatalf("failed to issue after enabling local sign-in: %v", err)
	}
	accept(strings.TrimPrefix(issued.SetupURL, link), http.StatusNoContent)
	actor = lead
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'reg','ns','second-uid','local',?,'second','[{"action":"server.view"}]')`, emailID, ns); err != nil {
		t.Fatal(err)
	}
	checkRefused()
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM server_access_memberships WHERE user_id=? AND server_uid='second-uid'", emailID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid) VALUES (?,'viewer','remote','*','workload','reg-2')", emailID); err != nil {
		t.Fatal(err)
	}
	checkRefused()
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM user_role_bindings WHERE user_id=? AND binding_kind='workload'", emailID); err != nil {
		t.Fatal(err)
	}
	remote, _ := rt.Registry.Get("remote")
	servers := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	other := fleetObject("GameServer", ns, "other", "other-uid")
	other.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(emailID, 10)})
	if _, err := servers.Create(ctx, other, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	checkRefused()
	if err := servers.Delete(ctx, other.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='member-inviter' AND permission='users:invite'"); err != nil {
		t.Fatal(err)
	}
	checkRefused()
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES ('member-inviter','users:invite')"); err != nil {
		t.Fatal(err)
	}
	if err := local.Delete(ctx, arena.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement := arena.DeepCopy()
	replacement.SetUID("replacement")
	if _, err := local.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	accept(emailToken, http.StatusForbidden)
	if err := local.Delete(ctx, arena.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Create(ctx, arena, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	accept(emailToken, http.StatusNoContent)
	accept(emailToken, http.StatusForbidden)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE user_id=?", emailID, 0)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='member-inviter' AND permission='users:lookup'"); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"new-player", "unknown-player"} {
		for _, endpoint := range []string{path + "/preview", path} {
			call(r, endpoint, target.UID, map[string]any{"operation": "invite", "subject": subject, "grants": body["grants"]}, 403)
			call(r, endpoint, target.UID, map[string]any{"operation": "invite", "subject": subject, "newAccount": newMemberAccount{Role: assignedServersOnly}, "grants": body["grants"]}, 403)
		}
	}
	for _, userID := range []int64{id, 9001} {
		call(r, path+"/preview", target.UID, map[string]any{"operation": "invite", "userId": userID, "grants": body["grants"]}, 403)
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES ('member-inviter','users:lookup'),('member-inviter','users:create')"); err != nil {
		t.Fatal(err)
	}
	body["newAccount"] = newMemberAccount{Role: assignedServersOnly}
	body["subject"] = "orphan-player"
	preview()
	orphan := confirm(200)
	stale := strings.TrimPrefix(orphan.SetupURL, link)
	if orphan.UserID == 0 || len(stale) != 43 {
		t.Fatal("expected a usable original setup link")
	}
	if err := store.DeleteUser(ctx, lead); err != nil {
		t.Fatal(err)
	}
	accept(stale, http.StatusForbidden)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE user_id=? AND issuer_id IS NULL AND token_hash IS NULL", orphan.UserID, 1)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=? AND server_uid='arena-uid'", orphan.UserID, 1)
	renewPath = path + "/" + strconv.FormatInt(orphan.UserID, 10) + "/invitation"
	actor = admin
	rescued := strings.TrimPrefix(renew().SetupURL, link)
	if len(rescued) != 43 || rescued == stale {
		t.Fatal("primary-admin renewal lost the original recipient or reused the old token")
	}
	accept(stale, http.StatusForbidden)
	accept(rescued, http.StatusNoContent)
	accept(rescued, http.StatusForbidden)
	count("SELECT COUNT(*) FROM member_account_invitations WHERE user_id=?", orphan.UserID, 0)
}

func TestMemberEnrollmentTransport(t *testing.T) {
	const origin = "GAMEPLANE_INVITE_PUBLIC_URL"
	const prefix = "GAMEPLANE_INVITE_SMTP_"
	for _, field := range []string{"USERNAME", "PASSWORD", "PORT", "TLS"} {
		t.Setenv(prefix+field, "")
	}
	t.Setenv(prefix+"HOST", "mail.example.org")
	t.Setenv(prefix+"FROM", "sender@example.org")
	for _, raw := range []string{"", "http://127.0.0.1:8080", "https://user@panel", "https://panel:",
		"https://panel:0", "https://panel:65536", "https://panel?", "https://panel#", "https://panel#token",
		"https://panel/login", "https://panel/%2f", "https://panel%2f", "https://[invalid]", "https://[::1]:99999"} {
		t.Setenv(origin, raw)
		if cfg := memberEnrollmentConfig(); cfg.loginURL != "" || cfg.smtp != nil {
			t.Errorf("invalid origin enabled setup: %q", raw)
		}
	}
	for _, base := range []string{"https://panel.example.org", "https://[2001:db8::1]:8443", "https://localhost:65535"} {
		t.Setenv(origin, base+"/")
		if cfg := memberEnrollmentConfig(); cfg.loginURL != base+"/login" || cfg.smtp == nil {
			t.Errorf("valid origin lost setup: %q", base)
		}
	}
	for field, invalid := range map[string][]string{
		"HOST": {"", "smtp.example.org:25", "mail/path"}, "PORT": {"0", "65536", "smtp", "-1"},
		"TLS": {"none", "plain"}, "USERNAME": {"alone"}, "PASSWORD": {"alone"},
		"FROM": {"", "sender@example.org,other@example.org"},
	} {
		t.Run(field, func(t *testing.T) {
			for _, value := range invalid {
				t.Setenv(prefix+field, value)
				if cfg := memberEnrollmentConfig(); cfg.smtp != nil || cfg.loginURL == "" {
					t.Error("invalid relay must disable only email")
				}
			}
		})
	}
	t.Setenv(prefix+"TLS", "implicit")
	t.Setenv(prefix+"PORT", "465")
	t.Setenv(prefix+"USERNAME", "relay")
	t.Setenv(prefix+"PASSWORD", "example")
	if cfg := memberEnrollmentConfig(); cfg.smtp == nil {
		t.Fatal("valid authenticated TLS relay unavailable")
	}
}
