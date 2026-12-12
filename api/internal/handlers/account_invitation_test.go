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
