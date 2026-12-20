package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestSFTPCredentialRevocationDuties(t *testing.T) {
	e := newSFTPLoginEnv(t)
	_, subject := e.seedUser(t, "x")
	pgBind(t, e.store, subject, assignedServersOnly)
	key, err := e.sessions.AddSFTPKey(t.Context(), subject, "one", sftpTestEd25519Line(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.sessions.GenerateAndStoreSFTPPassword(t.Context(), subject, 24); err != nil {
		t.Fatal(err)
	}
	actor := sftpDutyActor(t, e.store, "userSftp:read", "userSftp:revokeKey")
	h := sftpAdminRouter(actor, e.sessions, e.store, false)
	base := fmt.Sprintf("/%d/sftp", subject)
	if rec := sftpSelfDo(t, h, http.MethodGet, base, ""); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := sftpSelfDo(t, h, http.MethodDelete, base+"/password", ""); rec.Code != 403 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	admin := bindingTestAdmin(t, e.store)
	view := sftpSelfDo(t, h, http.MethodGet, fmt.Sprintf("/%d/sftp", admin), "")
	var projected map[string]any
	if err := json.Unmarshal(view.Body.Bytes(), &projected); err != nil || view.Code != 200 || projected["editable"] != false {
		t.Fatalf("protected SFTP view: %d %s", view.Code, view.Body)
	}
	adminKey, err := e.sessions.AddSFTPKey(t.Context(), admin, "privileged", sftpTestEd25519Line(t))
	if err != nil {
		t.Fatal(err)
	}
	if rec := sftpSelfDo(t, h, http.MethodDelete, fmt.Sprintf("/%d/sftp/keys/%d", admin, adminKey.ID), ""); rec.Code != 403 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// Incomplete ownership inventory cannot authorize a key removal.
	// The subsequent authorized request must still find the same key.
	withoutInventory := chi.NewRouter()
	withoutInventory.Use(testRuntimeSession(&access.Runtime{Store: e.store}, actor))
	mountSFTPRoutes(withoutInventory, e.sessions, e.store)
	if rec := sftpSelfDo(t, withoutInventory, http.MethodDelete, fmt.Sprintf("%s/keys/%d", base, key.ID), ""); rec.Code != http.StatusForbidden {
		t.Fatalf("missing ownership inventory: %d %s", rec.Code, rec.Body)
	}
	if rec := sftpSelfDo(t, h, http.MethodDelete, fmt.Sprintf("%s/keys/%d", base, key.ID), ""); rec.Code != 204 {
		t.Fatal(rec.Code, rec.Body.String())
	}
}
func TestSFTPEndpointAndTokenProjectionScopes(t *testing.T) {
	e := newSFTPClusterTestEnv(t, "local:2222")
	if _, _, err := e.sessions.CreateSFTPServiceToken(t.Context(), "remote-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sessions.SetSFTPClusterEndpoint(t.Context(), auth.SFTPClusterEndpoint{Cluster: "remote-a", Address: "remote:2222", HostKeyFingerprint: sftpClusterTestFP}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		duties []string
		want   sftpClusterCapabilities
	}{
		{[]string{"sftp:endpoint:read"}, sftpClusterCapabilities{ViewEndpoint: true}},
		{[]string{"sftp:endpoint:read", "sftp:endpoint:edit"}, sftpClusterCapabilities{ViewEndpoint: true, EditEndpoint: true}},
		{[]string{"sftp:tokens:read"}, sftpClusterCapabilities{ViewTokens: true}},
		{[]string{"sftp:tokens:read", "sftp:tokens:issue"}, sftpClusterCapabilities{ViewTokens: true, IssueToken: true}},
		{[]string{"sftp:tokens:read", "sftp:tokens:revoke"}, sftpClusterCapabilities{ViewTokens: true, RevokeToken: true}},
		{[]string{"sftp:tokens:read", "sftp:endpoint:edit"}, sftpClusterCapabilities{ViewTokens: true}},
	} {
		perms := map[string]struct{}{}
		for _, key := range c.duties {
			perms[key] = struct{}{}
		}
		u := &auth.User{ID: 1, Perms: map[string]map[string]map[string]struct{}{"remote-a": {"*": perms}}}
		get := func(cluster string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), http.MethodGet, "/clusters/"+cluster+"/sftp", nil)
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, req)
			return rec
		}
		rec := get("remote-a")
		var view sftpClusterView
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &keys); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 ||
			view.Capabilities != c.want || (keys["address"] != nil) != c.want.ViewEndpoint ||
			(keys["tokens"] != nil) != c.want.ViewTokens || (len(view.Tokens) > 0) != c.want.ViewTokens {
			t.Fatal(c, rec.Code, rec.Body.String())
		}
		if rec := get("remote-b"); rec.Code != 403 {
			t.Fatal("foreign cluster", rec.Code)
		}
	}
}
