package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestSFTPCredentialRevocationDuties(t *testing.T) {
	e := newSFTPLoginEnv(t)
	_, subject := e.seedUser(t, "x")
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
	adminKey, err := e.sessions.AddSFTPKey(t.Context(), admin, "privileged", sftpTestEd25519Line(t))
	if err != nil {
		t.Fatal(err)
	}
	if rec := sftpSelfDo(t, h, http.MethodDelete, fmt.Sprintf("/%d/sftp/keys/%d", admin, adminKey.ID), ""); rec.Code != 403 {
		t.Fatal(rec.Code, rec.Body.String())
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
		key              string
		endpoint, tokens bool
	}{{"sftp:endpoint:read", true, false}, {"sftp:tokens:read", false, true}} {
		u := &auth.User{ID: 1, Perms: map[string]map[string]map[string]struct{}{"remote-a": {"*": {c.key: {}}}}}
		get := func(cluster string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), http.MethodGet, "/clusters/"+cluster+"/sftp", nil)
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, req)
			return rec
		}
		rec := get("remote-a")
		var view sftpClusterView
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != 200 || (view.Address != nil) != c.endpoint || (len(view.Tokens) > 0) != c.tokens {
			t.Fatal(c, rec.Code, rec.Body.String())
		}
		if rec := get("remote-b"); rec.Code != 403 {
			t.Fatal("foreign cluster", rec.Code)
		}
	}
}
