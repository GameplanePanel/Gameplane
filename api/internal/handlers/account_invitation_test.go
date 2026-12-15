package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestAtomicInvitation(t *testing.T) {
	store := newTestStore(t)
	atomicInvitationCases(t, store)
}

func TestInvitationRejectsConflictingSelections(t *testing.T) {
	for _, payload := range []struct {
		body string
		dst  any
	}{
		{`{"account":{"username":"one","role":"admin"},"account":{"username":"two","role":"viewer"}}`, &invitationRequest{}},
		{`{"targets":[{"roleIds":["administrator"],"roleIds":["viewer"]}]}`, &invitationRequest{}},
		{`{"newAccount":{"role":"admin"},"newAccount":{"role":"@assigned-servers-only"}}`, &memberChange{}},
		{`{"userId":1,"USERID":2}`, &memberChange{}},
		{`{"key":1,"\u212aey":2}`, &struct{ Key int }{}},
		{`{"grants":[{"action":"members.edit","action":"server.view"}]}`, &memberChange{}},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/users/invitations", bytes.NewBufferString(payload.body))
		w := httptest.NewRecorder()
		if decodeInvitationRequest(w, req, payload.dst) || w.Code != http.StatusBadRequest {
			t.Fatalf("ambiguous invitation accepted: %s", payload.body)
		}
	}
}

func atomicInvitationCases(t *testing.T, store *db.Store) {
	ctx := t.Context()
	caller := &auth.User{Username: "invitation-admin"}
	if err := store.DB.QueryRowContext(ctx, "INSERT INTO users(username,role,display_name,email) VALUES (?,?,'','') RETURNING id", caller.Username, "admin").Scan(&caller.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, caller.ID, scope.DefaultCluster, "admin"); err != nil {
		t.Fatal(err)
	}
	var err error
	caller.Perms, err = auth.LoadPrimaryPerms(ctx, store.DB, caller.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := membershipHandler{store, audit.New(store)}
	version := "1"
	var generation int64 = 1
	resolve := func(_ context.Context, cluster, ns, name string) (access.Server, error) {
		obj := &unstructured.Unstructured{}
		obj.SetResourceVersion(version)
		obj.SetGeneration(generation)
		return access.Server{Object: obj, Target: access.Target{Cluster: cluster, RegistrationUID: "cluster-uid", Namespace: ns, NamespaceUID: "ns-uid", Name: name, UID: "uid-" + name}}, nil
	}
	g := access.DirectAssignment{Grants: []sa.Grant{{Action: "server.view"}}}
	target := invitationTarget{Cluster: scope.DefaultCluster, Namespace: scope.DefaultNamespace, Name: "one", UID: "uid-one", DirectAssignment: g}
	other := target
	other.Name = "two"
	other.UID = "uid-two"
	account := json.RawMessage(`{"role":"@assigned-servers-only","username":"invited"}`)
	call := func(preview bool, body invitationRequest) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		path := "/users/invitations"
		if preview {
			path += "/preview"
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(raw))
		w := httptest.NewRecorder()
		audit.Middleware(h.auditor)(h.invitation(preview, resolve)).ServeHTTP(w, req.WithContext(auth.WithUser(ctx, caller)))
		return w
	}
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := store.DB.QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s = %d, want %d, err %v", query, n, want, err)
		}
	}
	const users = "SELECT COUNT(*) FROM users WHERE username='invited'"
	const members = "SELECT COUNT(*) FROM server_access_memberships"
	body := invitationRequest{Account: account, Targets: []invitationTarget{target, other}}
	for _, raw := range []string{
		`{"username":"invited"}`,
		`{"username":"invited","role":""}`,
		`{"username":"invited","role":"viewer","role":"@assigned-servers-only"}`,
	} {
		for _, preview := range []bool{true, false} {
			w := call(preview, invitationRequest{Account: json.RawMessage(raw), Targets: body.Targets})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("invalid account choice %s: %d", raw, w.Code)
			}
		}
		count(users, 0)
		count(members, 0)
	}
	probe := func() string {
		t.Helper()
		w := call(true, body)
		var p struct {
			Preview string `json:"preview"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Preview == "" {
			t.Fatalf("preview %d: %s", w.Code, w.Body)
		}
		count(users, 0)
		count(members, 0)
		return p.Preview
	}
	empty := body
	empty.Targets = []invitationTarget{target, {Cluster: other.Cluster, Namespace: other.Namespace, Name: other.Name, UID: other.UID}}
	if w := call(false, empty); w.Code != 400 {
		t.Fatalf("empty selection %d", w.Code)
	}
	count(users, 0)
	count(members, 0)
	body.Preview = probe()
	generation++
	if w := call(false, body); w.Code != 409 {
		t.Fatalf("stale save %d: %s", w.Code, w.Body)
	}
	count(users, 0)
	count(members, 0)
	body.Preview = probe()
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", caller.ID); err != nil {
		t.Fatal(err)
	}
	if w := call(false, body); w.Code != 403 {
		t.Fatalf("removed authority %d: %s", w.Code, w.Body)
	}
	count(users, 0)
	count(members, 0)
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=0 WHERE id=?", caller.ID); err != nil {
		t.Fatal(err)
	}
	body.Preview = probe()
	version = "2" // A status-only write must leave the reviewed invitation valid.
	if w := call(false, body); w.Code != 200 {
		t.Fatalf("save %d: %s", w.Code, w.Body)
	}
	count(users, 1)
	count(members, 2)
	count("SELECT COUNT(*) FROM audit_events WHERE path='/users/invitations' AND status=200", 1)
	var raw string
	if err := store.DB.QueryRowContext(ctx, "SELECT reason FROM audit_events WHERE path='/users/invitations' AND status=200").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var entry struct {
		Subject int64 `json:"subjectId"`
		Targets []struct {
			Scope scope.WorkloadIdentity
			UID   string `json:"serverUid"`
			After access.DirectAssignment
		}
		OperationID string `json:"operationId"`
	}
	if err := json.Unmarshal([]byte(raw), &entry); err != nil || entry.Subject <= 0 || len(entry.Targets) != 2 || entry.OperationID != body.Preview {
		t.Fatalf("atomic invitation audit omitted one of its targets: %s", raw)
	}
	for _, target := range entry.Targets {
		if !target.Scope.Verified() || target.UID == "" || len(target.After.RoleIDs)+len(target.After.Grants) == 0 {
			t.Fatalf("unqualified invitation target: %+v", target)
		}
	}
	// Separate grants cannot attach to the pending account just created.
	// A linked OIDC account can receive an invitation only if that provider
	// still works when the grant commits.
	existing := invitationRequest{Username: "invited", Targets: []invitationTarget{target}}
	existing.Targets[0].Name, existing.Targets[0].UID = "three", "uid-three"
	existing.Targets[0].DirectAssignment = access.DirectAssignment{RoleIDs: []string{"viewer"}}
	refuseExisting := func() {
		t.Helper()
		for _, preview := range []bool{true, false} {
			if w := call(preview, existing); w.Code != http.StatusNotFound {
				t.Fatalf("ineligible bulk invitation: %d %s", w.Code, w.Body)
			}
		}
		count(members, 2)
	}
	refuseExisting()
	existing.Username = "linked-player"
	linked := seedUser(t, store, existing.Username, "operator", "")
	if err := store.SetClusterRoleBinding(ctx, nil, linked, scope.DefaultCluster, "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO oidc_links(user_id,issuer,subject,email) VALUES (?,'https://login.example','player','')", linked); err != nil {
		t.Fatal(err)
	}
	refuseExisting()
	store.HelmOIDCIssuer = "https://login.example"
	if _, err := store.DB.ExecContext(ctx, "UPDATE oidc_links SET subject='' WHERE user_id=?", linked); err != nil {
		t.Fatal(err)
	}
	refuseExisting()
	if _, err := store.DB.ExecContext(ctx, "UPDATE oidc_links SET subject='player' WHERE user_id=?", linked); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO oidc_links(user_id,issuer,subject,email)
		SELECT id,'https://login.example','stale','' FROM users WHERE username='invited'`); err != nil {
		t.Fatal(err)
	}
	existing.Username = "invited"
	refuseExisting()
	existing.Username = "linked-player"
	reviewExisting := func() {
		t.Helper()
		w := call(true, existing)
		var result struct{ Preview string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Preview == "" {
			t.Fatalf("linked invitation preview: %d %s", w.Code, w.Body)
		}
		existing.Preview = result.Preview
	}
	reviewExisting()
	store.HelmOIDCIssuer = ""
	refuseExisting()
	store.HelmOIDCIssuer = "https://login.example"
	reviewExisting()
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", linked); err != nil {
		t.Fatal(err)
	}
	refuseExisting()
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=0 WHERE id=?", linked); err != nil {
		t.Fatal(err)
	}
	reviewExisting()
	if w := call(false, existing); w.Code != http.StatusOK {
		t.Fatalf("linked invitation save: %d %s", w.Code, w.Body)
	}
	count(members, 3)
	count("SELECT COUNT(*) FROM users WHERE username='linked-player' AND role='operator'", 1)
	count("SELECT COUNT(*) FROM server_access_member_roles WHERE server_uid='uid-three' AND role_id='viewer'", 1)
	leadID := seedUser(t, store, "bulk-inviter-without-lookup", assignedServersOnly, "")
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'cluster-uid','ns-uid','uid-one',?,?,?,'[{"action":"server.view"},{"action":"members.view"},{"action":"members.invite"}]')`,
		leadID, target.Cluster, target.Namespace, target.Name); err != nil {
		t.Fatal(err)
	}
	caller = &auth.User{ID: leadID, Username: "bulk-inviter-without-lookup"}
	for _, username := range []string{"invited", "no-such-invitee"} {
		for _, preview := range []bool{true, false} {
			if w := call(preview, invitationRequest{Username: username, Targets: []invitationTarget{target}}); w.Code != http.StatusForbidden {
				t.Fatalf("lookup without panel duty returned %d: %s", w.Code, w.Body)
			}
		}
	}
}
