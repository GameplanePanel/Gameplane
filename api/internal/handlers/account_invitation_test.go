package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		if decodeAccessRequest(w, req, payload.dst) || w.Code != http.StatusBadRequest {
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
	rt := &access.Runtime{Store: store, Registry: bindingTestRegistry()}
	ctx = access.WithRuntime(ctx, rt)
	servers := rt.Registry.Default().Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace)
	names := []string{"one", "two", "three"}
	for i := range 65 {
		names = append(names, "selected-"+strconv.Itoa(i))
	}
	for _, name := range names {
		obj := fleetObject("GameServer", scope.DefaultNamespace, name, "uid-"+name)
		obj.SetResourceVersion("1")
		obj.SetGeneration(1)
		if _, err := servers.Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	update := func(version string, generation int64) {
		t.Helper()
		obj, err := servers.Get(ctx, "two", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		obj.SetResourceVersion(version)
		obj.SetGeneration(generation)
		if _, err := servers.Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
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
		audit.Middleware(h.auditor)(h.invitation(preview)).ServeHTTP(w, req.WithContext(auth.WithUser(ctx, caller)))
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
		`{"username":"invited","role":"viewer","email":"Player <player@example.com>"}`,
		`{"username":"invited","role":"viewer","email":"one@example.com,two@example.com"}`,
		`{"username":"invited","role":"viewer","email":"player@example.com\r\n"}`,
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
	update("2", 2)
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
	update("3", 2) // A status-only write must leave the reviewed invitation valid.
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
	checkInvitationTargetLimit(t, call, count, target)
	leadID := seedUser(t, store, "bulk-inviter-without-lookup", assignedServersOnly, "")
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'local-generation',?,'uid-one',?,?,?,'[{"action":"server.view"},{"action":"members.view"},{"action":"members.invite"}]')`,
		leadID, "uid-"+target.Namespace, target.Cluster, target.Namespace, target.Name); err != nil {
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

func checkInvitationTargetLimit(t *testing.T, call func(bool, invitationRequest) *httptest.ResponseRecorder, count func(string, int), target invitationTarget) {
	t.Helper()
	const users = "SELECT COUNT(*) FROM users WHERE username='bulk-targets'"
	const members = `SELECT COUNT(*) FROM server_access_memberships m JOIN users u ON u.id=m.user_id WHERE u.username='bulk-targets'`
	body := invitationRequest{Account: json.RawMessage(`{"username":"bulk-targets","role":"@assigned-servers-only"}`)}
	targets := make([]invitationTarget, 65)
	for i := range targets {
		entry := target
		entry.Name = "selected-" + strconv.Itoa(i)
		entry.UID = "uid-" + entry.Name
		targets[i] = entry
	}
	unqualified := target
	unqualified.UID = ""
	for _, invalid := range [][]invitationTarget{nil, targets, {target, target}, {unqualified}} {
		body.Targets = invalid
		for _, preview := range []bool{true, false} {
			if w := call(preview, body); w.Code != http.StatusBadRequest {
				t.Fatalf("invalid selection of %d targets: %d %s", len(invalid), w.Code, w.Body)
			}
		}
		count(users, 0)
	}
	body.Targets = targets[:64]
	w := call(true, body)
	var response struct {
		Preview string
		Targets []invitationImpact
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Preview == "" || len(response.Targets) != 64 {
		t.Fatalf("incomplete preview at the target limit: HTTP %d, %d targets", w.Code, len(response.Targets))
	}
	for i, impact := range response.Targets {
		if impact.UID != body.Targets[i].UID || !slices.ContainsFunc(impact.Decisions, func(change access.Change) bool {
			return change.After.Request.Action == "server.view" && change.Before.Status == access.Denied && change.After.Status == access.Permitted
		}) {
			t.Fatalf("preview omitted the reviewed server.view grant for %s", body.Targets[i].UID)
		}
	}
	count(users, 0)
	body.Preview = response.Preview
	// Even a valid receipt must not carry over to another selection.
	body.Targets = targets[1:]
	if w := call(false, body); w.Code != http.StatusConflict {
		t.Fatalf("replaced reviewed server: HTTP %d", w.Code)
	}
	count(users, 0)
	body.Targets = targets[:64]
	if w := call(false, body); w.Code != http.StatusOK {
		t.Fatalf("save at the target limit: %d %s", w.Code, w.Body)
	}
	count(users, 1)
	count(members, 64)
	count(members+" AND m.server_uid='uid-selected-64'", 0)
	count(members+" AND m.server_uid='uid-selected-0'", 1)
}
