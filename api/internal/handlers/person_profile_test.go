package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestPersonProfileExposesOnlyVerifiedAccountDataToPrimaryAdmins(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	admin := &auth.User{Username: "profile-admin"}
	admin.ID = seedUser(t, store, admin.Username, "admin", "")
	bindAccountActor(t, store, admin, "admin")
	member := &auth.User{Username: "alex"}
	member.ID = seedUser(t, store, member.Username, "viewer", "")
	bindAccountActor(t, store, member, "viewer")
	r := chi.NewRouter()
	MountAccessReview(r, store, nil, bindingTestRegistry(), "")
	get := func(actor *auth.User) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, actor), http.MethodGet, "/access/people/"+strconv.FormatInt(member.ID, 10), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := get(member); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "example.com") {
		t.Fatalf("unprivileged profile response: %d %s", w.Code, w.Body.String())
	}
	read := func() personProfile {
		t.Helper()
		w := get(admin)
		var body struct{ Profile personProfile }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Profile.ID != member.ID {
			t.Fatalf("profile response: %d %s", w.Code, w.Body.String())
		}
		return body.Profile
	}
	p := read()
	if p.Username != "alex" || p.GivenName != "" || p.FamilyName != "" || p.AvatarURL != "" || p.LastSignInAt != "" || len(p.Providers) != 0 || p.ActiveSessions != 0 {
		t.Fatalf("pending account profile: %+v", p)
	}
	if _, err := time.Parse(time.RFC3339, p.CreatedAt); err != nil {
		t.Fatalf("ambiguous creation date %q", p.CreatedAt)
	}
	seedRole(t, store, "person-reader", "servers:inventory")
	ns := scope.DefaultNamespace
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
		VALUES (?, 'person-reader', 'remote', ?, 'workload', 'remote-generation', ?)`, member.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	checkBinding := func(active, revocable, rebindable bool) {
		t.Helper()
		w := get(admin)
		var body struct {
			Bindings []struct {
				RoleName                      string
				Active, Revocable, Rebindable *bool
			}
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Bindings) != 1 {
			t.Fatalf("person binding response: %d %s", w.Code, w.Body.String())
		}
		b := body.Bindings[0]
		if b.RoleName != "person-reader" || b.Active == nil || *b.Active != active || b.Revocable == nil || *b.Revocable != revocable || b.Rebindable == nil || *b.Rebindable != rebindable {
			t.Fatalf("incorrect person binding actions: %s", w.Body.String())
		}
	}
	checkBinding(true, true, false)
	if _, err := store.DB.ExecContext(ctx, `UPDATE user_role_bindings SET namespace_uid='stale' WHERE user_id=? AND binding_kind='workload'`, member.ID); err != nil {
		t.Fatal(err)
	}
	checkBinding(false, false, true)
	if _, err := store.DB.ExecContext(ctx, `UPDATE user_role_bindings SET cluster='removed' WHERE user_id=? AND binding_kind='workload'`, member.ID); err != nil {
		t.Fatal(err)
	}
	checkBinding(false, false, false)
	if err := store.SetConfigValue(ctx, "auth", `{"providers":[{"kind":"oidc","name":"staff","displayName":"Staff SSO","issuer":"https://staff.test","clientID":"gameplane","enabled":true}]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO oidc_links(user_id,issuer,subject,given_name,family_name,picture_url) VALUES (?, 'https://invalid.test','','Unverified','Name','https://invalid.test/alex')`, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO oidc_links(user_id,issuer,subject,given_name,family_name,picture_url) VALUES (?, 'https://staff.test','private-subject','Alex','Li','https://elsewhere.test/alex')`, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE users SET pw_hash='fixture',last_sign_in_at='2026-10-01 09:30:00' WHERE id=?`, member.ID); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for i, session := range []struct {
		expires string
		epoch   int
	}{{future, 0}, {future, 1}, {"1999-01-02T03:04:05Z", 0}, {"not-a-date", 0}} {
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO sessions(token,user_id,csrf_token,expires_at,session_epoch) VALUES (?,?, 'private-token',?,?)`,
			strconv.Itoa(i), member.ID, session.expires, session.epoch); err != nil {
			t.Fatal(err)
		}
	}
	p = read()
	if p.DisplayName != "alex" || p.Email != "alex@example.com" || p.GivenName != "Alex" || p.FamilyName != "Li" || p.AvatarURL != "" ||
		p.ActiveSessions != 1 || p.LastSignInAt != "2026-10-01T09:30:00Z" || len(p.Providers) != 2 || p.Providers[0].Kind != "local" || p.Providers[1] != (personProvider{Kind: "oidc", Label: "Staff SSO"}) {
		t.Fatalf("linked account profile: %+v", p)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,targets,primary_role)
		VALUES(?,?,'','','','',0,'[]','viewer')`, member.ID, admin.ID); err != nil {
		t.Fatal(err)
	}
	if p := read(); p.ActiveSessions != 0 {
		t.Fatalf("pending setup counted stale sessions: %+v", p)
	}
	if _, err := store.DB.ExecContext(ctx, `DELETE FROM member_account_invitations WHERE user_id=?`, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE users SET suspended=1 WHERE id=?`, member.ID); err != nil {
		t.Fatal(err)
	}
	p = read()
	if !p.Suspended || p.ActiveSessions != 0 {
		t.Fatalf("suspended account profile: %+v", p)
	}
	raw := get(admin).Body.String()
	for _, secret := range []string{"private-subject", "private-token", "fixture", "staff.test", "elsewhere.test"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("sensitive identity details leaked: %s", raw)
		}
	}
}
