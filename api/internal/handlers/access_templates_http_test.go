package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

const publicationIdentity = "oci:registry.example/games/arena#spki-sha256:publisher"
const publicationOperatorNS = "gameplane-system"

func publicationClient(t *testing.T, cluster, alias string) (*kube.Client, *unstructured.Unstructured) {
	t.Helper()
	spec := map[string]any{
		"game": "cs2", "image": "registry.example/arena:stable",
		"rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{
			map[string]any{"id": "pause-match", "transport": "rcon", "command": "mp_pause_match"},
			map[string]any{"id": "resume-match", "transport": "rcon", "command": "mp_unpause_match"},
		}},
		"configSchema": []any{map[string]any{"name": "message", "type": "string"}},
		"serverAccess": map[string]any{
			"permissions": []any{
				map[string]any{"id": "pause", "action": "actions.run", "selector": map[string]any{"actionId": "pause-match"}},
				map[string]any{"id": "field", "action": "settings.game.view", "selector": map[string]any{"field": "message"}},
			},
			"baseRoleAdditions": []any{map[string]any{"baseRole": sa.Operator, "permissions": []any{"pause", "field"}}},
			"roles":             []any{map[string]any{"id": "referee", "displayName": "Referee", "permissions": []any{"pause"}}},
		},
	}
	return verifiedTemplateClient(t, cluster, alias, publicationIdentity, spec)
}

func verifiedTemplateClient(t *testing.T, cluster, alias, identity string, spec map[string]any) (*kube.Client, *unstructured.Unstructured) {
	t.Helper()
	obj := fleetObject("GameTemplate", "", alias, "tpl-"+cluster)
	obj.Object["spec"] = spec
	controller := true
	owner := metav1.OwnerReference{APIVersion: obj.GetAPIVersion(), Kind: "Module", Name: alias, UID: types.UID("module-" + cluster), Controller: &controller}
	obj.SetOwnerReferences([]metav1.OwnerReference{owner})
	digest, err := provenance.SpecDigest(spec)
	if err != nil {
		t.Fatal(err)
	}
	proof := provenance.TemplateProof{Identity: identity, Bundle: "sha256:bundle", TemplateUID: string(obj.GetUID()), ModuleUID: string(owner.UID), SpecDigest: digest}
	obj.SetAnnotations(map[string]string{provenance.ProofAnnotation: proof.Name()})
	raw, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	server := fleetObject("GameServer", scope.DefaultNamespace, "arena", "server-"+cluster)
	server.SetResourceVersion("1")
	server.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": alias}}
	client := fleetTestClient(obj, server)
	for name, uid := range map[string]string{metav1.NamespaceSystem: "reg-" + cluster, scope.DefaultNamespace: "ns-" + cluster} {
		if _, err := client.Typed.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: proof.Name(), Namespace: publicationOperatorNS, OwnerReferences: []metav1.OwnerReference{owner}}, Immutable: &controller, Data: map[string]string{"proof.json": string(raw)}}
	if _, err := client.Typed.CoreV1().ConfigMaps(publicationOperatorNS).Create(t.Context(), cm, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return client, obj
}

func TestProtectedTemplatePublicationAcrossInstallations(t *testing.T) {
	store := newTestStore(t)
	admin := bindingTestAdmin(t, store)
	member := seedUser(t, store, "member", "@assigned-servers-only", "")
	serverAdmin := seedUser(t, store, "server-admin", "@assigned-servers-only", "")
	author := seedUser(t, store, "author", "@assigned-servers-only", "")
	seedRole(t, store, "template-author", "templates:write")
	local, installed := publicationClient(t, "local", "local-release")
	remote, _ := publicationClient(t, "away", "renamed-release")
	reg := kube.NewRegistry("local")
	reg.Set("local", local)
	registration := newCluster("away", nil, nil)
	registration.SetUID("reg-away")
	if _, err := local.Clusters().Create(t.Context(), registration, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	reg.SetWithUID("away", "reg-away", remote)
	templates := local.Dynamic.Resource(kube.GVRs["templates"])
	copiedTemplate := installed.DeepCopy()
	copiedTemplate.SetName("copied")
	copiedTemplate.SetUID("copy-uid")
	if _, err := templates.Create(t.Context(), copiedTemplate, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, cl := range []string{"local", "away"} {
		if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES (?,?,?,'arena',?,?,?,'[]')`, member, cl, scope.DefaultNamespace, "reg-"+cl, "ns-"+cl, "server-"+cl); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES (?,?,?,?,?)`, member, "reg-"+cl, "ns-"+cl, "server-"+cl, sa.Operator); err != nil {
			t.Fatal(err)
		}
		// Isolate the delegated transition. An Operator with the console can
		// already run installed commands independently of a publication.
		if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES (?,?,?,?,?,?,'arena',?,'console.send','[]')`, "console-"+cl, member, cl, "reg-"+cl, scope.DefaultNamespace, "ns-"+cl, "server-"+cl); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid) VALUES (?,'template-author','local','*','workload','reg-local')`, author); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES (?,'local',?,'arena','reg-local','ns-local','server-local','[]')`, serverAdmin, scope.DefaultNamespace); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id)
		VALUES (?,'reg-local','ns-local','server-local','administrator')`, serverAdmin); err != nil {
		t.Fatal(err)
	}
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	perms, err := sessions.LoadPerms(t.Context(), author)
	if err != nil || !(&auth.User{Perms: perms}).Can("templates:write", false, "local", "") {
		t.Fatalf("fixture cannot author templates: %v", err)
	}
	adminToken, adminCSRF, err := sessions.Create(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	authorToken, authorCSRF, err := sessions.Create(t.Context(), author)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	serverAdminToken, serverAdminCSRF, err := sessions.Create(t.Context(), serverAdmin)
	if err != nil {
		t.Fatal(err)
	}
	auditor := audit.New(store)
	router.Use(audit.Middleware(auditor))
	router.Use(sessions.Authenticate)
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg, OperatorNamespace: publicationOperatorNS}, rbac.NewFileAccess(reg, reg)))
	MountTemplateReview(router, store, auditor)
	MountServerRoles(router, store, auditor)
	MountServerMembers(router, store, auditor)
	call := func(token, csrf, method, path string, body any, status int, out any) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(raw))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, status, res.Body)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const path = "/access/templates/local-release"
	change := map[string]string{"operation": "approve"}
	var before struct {
		Candidate              sa.Candidate
		Policy                 access.Publication
		TemplateUID, ServerUID string
	}
	call(adminToken, adminCSRF, "GET", path+"?expectedTemplateUid=tpl-local", nil, 200, &before)
	if before.TemplateUID != "tpl-local" || before.ServerUID != "" || before.Candidate.Identity != publicationIdentity || len(before.Candidate.Permissions) != 2 || len(before.Policy.Permissions) != 0 {
		t.Fatalf("unexpected installed candidate: %+v", before)
	}
	const optional = "quick:resume-match"
	if choices := before.Candidate.QuickActions; len(choices) != 1 || choices[0].ID != optional || choices[0].Selector.ActionID != "resume-match" {
		t.Fatalf("only the undeclared command should be offered separately: %+v", choices)
	}
	var preview struct {
		Candidate              sa.Candidate
		Selection              access.PublicationChange
		TemplateUID, ServerUID string
		Targets                []policyTarget
		Usernames              map[int64]string
		Installations          []templateInstallation
		MatchingServers        []templateMatch
		AffectedServerCount    int
		Future, Partial        bool
		Preview                string
	}
	// Copying a signed installation's annotation does not make the copy
	// reviewable, even under a distinct installation-local identity.
	const copiedPath = "/access/templates/copied"
	call(adminToken, adminCSRF, "GET", copiedPath, nil, 409, nil)
	call(adminToken, adminCSRF, "POST", copiedPath+"/preview", change, 409, nil)
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	if !reflect.DeepEqual(preview.Candidate, before.Candidate) || preview.Selection != (access.PublicationChange{Operation: "approve"}) ||
		preview.TemplateUID != "tpl-local" || preview.ServerUID != "" {
		t.Fatalf("preview omitted or changed the candidate or operation: %+v", preview)
	}
	if !preview.Partial || len(preview.Installations) != 2 || preview.Preview == "" {
		t.Fatalf("invalid proof was trusted or hidden: %+v", preview)
	}
	incompleteToken := preview.Preview
	confirmed := map[string]string{"operation": "approve", "preview": incompleteToken}
	for _, bad := range []struct {
		query string
		want  int
	}{
		{"?expectedTemplateUid=old", 409},
		{"?server=arena&expectedTemplateUid=old", 409},
		{"?server=arena&expectedServerUid=old", 409},
		{"?expectedServerUid=server-local", 400},
		{"?server=arena&server=arena", 400},
		{"?server=", 400},
		{"?expectedTemplateUid=", 400},
		{"?server=arena&expectedServerUid=", 400},
		{"?server=arena&expectedServerUid=server-local&%65xpectedServerUid=old", 400},
		{"?expectedTemplateUid=tpl-local&ExpectedTemplateUid=old", 400},
	} {
		call(adminToken, adminCSRF, "GET", path+bad.query, nil, bad.want, nil)
		call(adminToken, adminCSRF, "POST", path+"/preview"+bad.query, change, bad.want, nil)
		call(adminToken, adminCSRF, "PUT", path+bad.query, confirmed, bad.want, nil)
	}
	// The same signed proposal is present at each alias. A confirmation must
	// still identify which installation or effective server was reviewed.
	call(adminToken, adminCSRF, "PUT", "/access/templates/renamed-release?cluster=away", confirmed, http.StatusConflict, nil)
	const pinned = "?server=arena&expectedTemplateUid=tpl-local&expectedServerUid=server-local"
	call(adminToken, adminCSRF, "PUT", path+pinned, confirmed, http.StatusConflict, nil)
	var effective struct {
		Candidate              sa.Candidate
		TemplateUID, ServerUID string
	}
	call(adminToken, adminCSRF, "GET", path+pinned, nil, http.StatusOK, &effective)
	if effective.ServerUID != "server-local" || effective.TemplateUID != "tpl-local" || effective.Candidate.Identity != publicationIdentity {
		t.Fatalf("wrong effective template selection: %+v", effective)
	}
	copiedTemplate.SetAnnotations(nil)
	copiedTemplate.SetOwnerReferences(nil)
	if _, err := templates.Update(t.Context(), copiedTemplate, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call(adminToken, adminCSRF, "PUT", path, map[string]string{"operation": "approve", "preview": incompleteToken}, 409, nil)
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	if preview.Partial || preview.Preview == incompleteToken {
		t.Fatal("proof repair did not refresh coverage and invalidate the partial review")
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", member); err != nil {
		t.Fatal(err)
	}
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	foundDormant := false
	for _, target := range preview.Targets {
		if target.UserID == member && target.Suspended && len(target.Decisions) != 0 {
			foundDormant = true
		}
	}
	if !foundDormant {
		t.Fatal("missing suspended member's reactivation impact")
	}
	dormantToken := preview.Preview
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,targets)
		VALUES (?,?,'','','','',0,'[]')`, member, admin); err != nil {
		t.Fatal(err)
	}
	preview.Targets = nil
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	pending := 0
	for _, target := range preview.Targets {
		if target.UserID == member && target.Suspended && target.PendingSetup && len(target.Decisions) > 0 {
			pending++
		}
	}
	if pending != 2 || preview.Preview == dormantToken {
		t.Fatalf("missing pending reactivation or unchanged confirmation: %+v", preview)
	}
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM member_account_invitations WHERE user_id=?", member); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", member); err != nil {
		t.Fatal(err)
	}
	preview.Targets = nil
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	if preview.Preview == dormantToken {
		t.Fatal("suspension status must be part of the reviewed impact")
	}
	if preview.Preview == "" || !preview.Future || preview.Partial {
		t.Fatalf("incomplete preview: %+v", preview)
	}
	if len(preview.Installations) != 2 || preview.Installations[0].Template != "renamed-release" ||
		preview.Installations[1].Template != "local-release" || len(preview.MatchingServers) != 2 || preview.AffectedServerCount != 2 {
		t.Fatalf("expected distinct verified aliases and targets: %+v", preview)
	}
	seen := map[string]map[string]bool{}
	if preview.Usernames[member] != "member" {
		t.Fatal("missing account name in template impact preview")
	}
	affectedUsers := map[int64]bool{}
	for _, target := range preview.Targets {
		affectedUsers[target.UserID] = true
		if target.UserID != member {
			continue
		}
		if target.UID != "server-"+target.Cluster || target.Namespace != scope.DefaultNamespace {
			t.Fatalf("unverified preview target: %+v", target)
		}
		seen[target.Cluster] = map[string]bool{}
		for _, d := range target.Decisions {
			req := d.After.Request
			if d.Before.Status == access.Permitted || d.After.Status != access.Permitted || req.Selector.Template != publicationIdentity || req.Selector.Definition == "" {
				continue
			}
			if req.Action == "actions.run" && req.Selector.ActionID == "pause-match" || req.Action == "settings.game.view" && req.Selector.Field == "message" {
				seen[target.Cluster][req.Action] = true
			}
		}
	}
	for _, cl := range []string{"local", "away"} {
		if len(seen[cl]) != 2 {
			t.Fatalf("%s action/field transitions missing: %+v", cl, seen)
		}
	}
	if len(preview.Usernames) != len(affectedUsers) {
		t.Fatal("preview included names outside its affected accounts")
	}
	change["preview"] = preview.Preview
	for _, body := range []json.RawMessage{
		json.RawMessage(`{"operation":"approve","id":"pause"}`),
		json.RawMessage(`{"operation":"reject","base":"viewer"}`),
		json.RawMessage(`{"operation":"withdraw","id":"field"}`),
		json.RawMessage(`{"operation":"publish-role","id":"referee","base":"viewer"}`),
		json.RawMessage(`{"operation":"publish-permission","id":"pause","base":"operator"}`),
		json.RawMessage(`{"operation":"reapprove","id":"pause","base":"administrator"}`),
		json.RawMessage(`{"operation":"activate-recommendation","id":"pause","base":"viewer"}`),
		json.RawMessage(`{"operation":"withdraw-declared","id":"pause","base":"operator"}`),
		json.RawMessage(`{"operation":"withdraw-recommendation","id":"pause","base":"operator"}`),
		json.RawMessage(`{"operation":"publish-permission"}`),
		json.RawMessage(`{"operation":"withdraw-declared"}`),
		json.RawMessage(`{"operation":"reject","Operation":"approve","preview":"` + preview.Preview + `"}`),
		json.RawMessage(`{"operation":"publish-permission","id":"field","ID":"pause"}`),
		json.RawMessage(`{"operation":"approve","preview":"stale","preview":"` + preview.Preview + `"}`),
	} {
		call(adminToken, adminCSRF, "POST", path+"/preview", body, 400, nil)
		call(adminToken, adminCSRF, "PUT", path, body, 400, nil)
	}
	var approvals int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM access_template_reviews").Scan(&approvals); err != nil || approvals != 0 {
		t.Fatalf("ambiguous request wrote %d template reviews: %v", approvals, err)
	}
	call(authorToken, authorCSRF, "GET", path, nil, 403, nil)
	call(authorToken, authorCSRF, "POST", path+"/preview", change, 403, nil)
	call(authorToken, authorCSRF, "PUT", path, change, 403, nil)
	call(serverAdminToken, serverAdminCSRF, "POST", path+"/preview", change, 403, nil)
	call(serverAdminToken, serverAdminCSRF, "PUT", path, change, 403, nil)
	changed := installed.DeepCopy()
	if err := unstructured.SetNestedField(changed.Object, "registry.example/arena:changed", "spec", "image"); err != nil {
		t.Fatal(err)
	}
	if _, err := templates.Update(t.Context(), changed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call(adminToken, adminCSRF, "PUT", path, change, 409, nil)
	var read struct {
		Candidate sa.Candidate
		Policy    access.Publication
	}
	const alias = "/access/templates/renamed-release?cluster=away"
	call(adminToken, adminCSRF, "GET", alias, nil, 200, &read)
	if read.Policy.Identity != publicationIdentity || len(read.Policy.Permissions) != 0 {
		t.Fatalf("stale preview published shared policy: %+v", read.Policy)
	}
	if _, err := templates.Update(t.Context(), installed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	delete(change, "preview")
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	change["preview"] = preview.Preview
	// An assignment can change while the server x account impact is being
	// evaluated, independently of access_reset_state.revision. The final
	// inventory and SQL rechecks must run without holding a writer open.
	reads := 0
	local.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
		reads++
		if store.DB.Stats().InUse != 0 {
			t.Fatal("cluster lookup held a policy transaction")
		}
		if reads == 2 {
			if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET role_source='sso' WHERE id=?", member); err != nil {
				t.Fatal(err)
			}
		}
		return false, nil, nil
	})
	call(adminToken, adminCSRF, "PUT", path, change, 409, nil)
	if reads < 2 {
		t.Fatal("confirmation did not recheck the workload inventory")
	}
	call(adminToken, adminCSRF, "PUT", path, change, 409, nil)
	delete(change, "preview")
	call(adminToken, adminCSRF, "POST", path+"/preview", change, 200, &preview)
	change["preview"] = preview.Preview
	call(adminToken, adminCSRF, "PUT", path, change, 204, nil)
	var records int
	var reason string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*),MIN(reason) FROM audit_events WHERE method='PUT' AND path=? AND status=204", path).Scan(&records, &reason); err != nil || records != 1 {
		t.Fatalf("publication audit records=%d err=%v", records, err)
	}
	var event struct {
		Reviewer    int64              `json:"reviewerId"`
		OperationID string             `json:"operationId"`
		After       access.Publication `json:"after"`
		Changes     []policyTarget     `json:"changes"`
	}
	if json.Unmarshal([]byte(reason), &event) != nil || event.Reviewer != admin || event.OperationID != preview.Preview ||
		event.After.Identity != publicationIdentity || len(event.After.Permissions) != 2 || len(event.Changes) != len(preview.Targets) {
		t.Fatal("publication audit omitted the confirmed qualified semantics or effective action changes")
	}
	call(adminToken, adminCSRF, "GET", alias, nil, 200, &read)
	if read.Candidate.Identity != publicationIdentity || read.Policy.LastDecision != "approve" || len(read.Policy.Permissions) != 2 {
		t.Fatalf("verified alias did not share publication: %+v", read)
	}
	var library struct {
		TemplateGrants     []sa.Grant
		RoleTemplateGrants map[string][]sa.Grant
		Roles              []db.LiveServerRole
	}
	call(authorToken, authorCSRF, "GET", "/access/roles", nil, 403, nil)
	call(adminToken, adminCSRF, "GET", "/access/roles", nil, 200, &library)
	if len(library.TemplateGrants) != 2 {
		t.Fatalf("reusable role choices: %+v", library.TemplateGrants)
	}
	referee := sa.TemplateRoleID(publicationIdentity, "referee")
	conditional := library.RoleTemplateGrants[referee]
	if len(conditional) != 1 || conditional[0].TemplatePermission == nil || conditional[0].TemplatePermission.ID != "pause" ||
		conditional[0].TemplatePermission.Template != publicationIdentity || len(library.RoleTemplateGrants[sa.Operator]) != 2 {
		t.Fatalf("role library lost the template role or its additions to a built-in: %+v", library.RoleTemplateGrants)
	}
	for _, role := range library.Roles {
		for _, grant := range role.Grants {
			if grant.TemplatePermission != nil {
				t.Fatalf("contributed grant leaked into the editable role definition: %+v", role)
			}
		}
	}
	pause := library.TemplateGrants[1]
	if pause.TemplatePermission == nil || pause.TemplatePermission.ID != "pause" ||
		pause.TemplatePermission.Template != publicationIdentity || len(pause.Selectors) != 1 || pause.Selectors[0].ActionID != "pause-match" {
		t.Fatalf("published command missing its reviewed definition: %+v", pause)
	}
	const rolePath = "/access/roles/arena-lead"
	roleChange := db.ServerRoleChange{Operation: "create", Name: "Arena lead"}
	var reviewed struct{ Preview string }
	writeRole := func() {
		t.Helper()
		call(adminToken, adminCSRF, "POST", rolePath+"/preview", roleChange, 200, &reviewed)
		call(adminToken, adminCSRF, "PUT", rolePath, struct {
			db.ServerRoleChange
			Preview string `json:"preview"`
		}{roleChange, reviewed.Preview}, 200, nil)
	}
	wrong := pause
	wrong.Selectors = []sa.Selector{pause.Selectors[0]}
	wrong.Selectors[0].ActionID = "other-command"
	roleChange.Grants = []sa.Grant{wrong}
	call(adminToken, adminCSRF, "POST", rolePath+"/preview", roleChange, 400, nil)
	roleChange.Grants = []sa.Grant{pause, pause}
	call(adminToken, adminCSRF, "POST", rolePath+"/preview", roleChange, 400, nil)
	roleChange.Grants = []sa.Grant{pause, {Action: pause.Action, Selectors: pause.Selectors}}
	writeRole()
	var copied struct {
		Candidate sa.Candidate
		Policy    access.Publication
	}
	call(adminToken, adminCSRF, "GET", copiedPath, nil, 200, &copied)
	if copied.Candidate.Identity != "installation:reg-local/copy-uid" || len(copied.Policy.Permissions) != 0 {
		t.Fatalf("copied template shared provenance: %+v", copied)
	}
	independent, err := db.Open(t.Context(), "sqlite", filepath.Join(t.TempDir(), "independent-panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = independent.Close() })
	if err := independent.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	otherPanel, err := access.ReadPublication(t.Context(), independent.DB, publicationIdentity)
	if err != nil || len(otherPanel.Permissions) != 0 || len(otherPanel.Declared) != 0 {
		t.Fatal("independent panel reused this panel's approval", err)
	}
	source := map[string]string{"operation": "withdraw-declared", "base": sa.Operator}
	call(authorToken, authorCSRF, "POST", path+"/preview", source, 403, nil)
	call(adminToken, adminCSRF, "POST", path+"/preview", source, 200, &preview)
	if preview.AffectedServerCount != 2 {
		t.Fatalf("declared source withdrawal omitted a matching installation: %+v", preview)
	}
	source["preview"] = preview.Preview
	call(adminToken, adminCSRF, "PUT", path, source, 204, nil)
	var remaining struct{ Policy access.Publication }
	call(adminToken, adminCSRF, "GET", alias, nil, 200, &remaining)
	if len(remaining.Policy.Declared) != 0 || len(remaining.Policy.Permissions) != 2 {
		t.Fatalf("source withdrawal altered separately published permissions: %+v", remaining.Policy)
	}
	// A direct custom selection follows an explicit, compatible reapproval.
	// The other installation is still running the prior implementation.
	custom := seedUser(t, store, "custom-referee", assignedServersOnly, "custom-referee-password")
	const members = "/servers/arena/access/members"
	invite := map[string]any{"operation": "invite", "userId": custom, "grants": []sa.Grant{{Action: "server.view"}, pause}}
	for _, suffix := range []string{"", "?cluster=away"} {
		delete(invite, "preview")
		call(adminToken, adminCSRF, "POST", members+"/preview"+suffix, invite, http.StatusOK, &reviewed)
		invite["preview"] = reviewed.Preview
		call(adminToken, adminCSRF, "POST", members+suffix, invite, http.StatusNoContent, nil)
	}
	servers := local.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace)
	live, err := servers.Get(t.Context(), "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(live.Object, "registry.example/arena:next", "spec", "image"); err != nil {
		t.Fatal(err)
	}
	if _, err := servers.Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	reapprove := map[string]string{"operation": "reapprove", "id": "pause"}
	preview.Targets = nil
	preview.Selection = access.PublicationChange{}
	call(adminToken, adminCSRF, "POST", path+"/preview"+pinned, reapprove, http.StatusOK, &preview)
	if reflect.DeepEqual(preview.Candidate, effective.Candidate) || preview.ServerUID != "server-local" || preview.TemplateUID != "tpl-local" ||
		preview.Selection != (access.PublicationChange{Operation: "reapprove", ID: "pause"}) {
		t.Fatalf("changed package reused old review semantics: %+v", preview)
	}
	var current struct{ Candidate sa.Candidate }
	call(adminToken, adminCSRF, "GET", path+pinned, nil, http.StatusOK, &current)
	if !reflect.DeepEqual(current.Candidate, preview.Candidate) {
		t.Fatal("preview does not echo the current candidate")
	}
	changes := map[string]bool{}
	for _, target := range preview.Targets {
		if target.UserID != custom {
			continue
		}
		for _, delta := range target.Decisions {
			if delta.After.Request.Action != "actions.run" || delta.After.Request.Selector.ActionID != "pause-match" {
				continue
			}
			gain, loss := delta.After, delta.Before
			if target.Cluster == "away" {
				gain, loss = delta.Before, delta.After
			}
			if gain.Status == access.Permitted && loss.Status != access.Permitted && len(gain.Grants) == 1 &&
				gain.Grants[0].Kind == "direct-grant" && gain.Grants[0].Permission == "pause" {
				changes[target.Cluster] = true
			}
		}
	}
	if !changes["local"] || !changes["away"] {
		t.Fatalf("custom grant transitions across versions: %v", changes)
	}
	reapprove["preview"] = preview.Preview
	call(adminToken, adminCSRF, "PUT", path+pinned, reapprove, http.StatusNoContent, nil)
	rt := access.Runtime{Store: store, Registry: reg, OperatorNamespace: publicationOperatorNS}
	for _, cluster := range []string{"local", "away"} {
		srv, err := rt.Resolve(t.Context(), cluster, scope.DefaultNamespace, "arena")
		if err != nil {
			t.Fatal(err)
		}
		snap, err := access.Load(t.Context(), store, custom, srv.Target)
		if err != nil {
			t.Fatal(err)
		}
		req := srv.Request("actions.run", sa.Selector{ActionID: "pause-match"}, access.Projection("actions.run"))
		actual := snap.Decide(req, srv.Gates(auth.WithUser(t.Context(), &auth.User{ID: custom})))
		if (actual.Status == access.Permitted) != (cluster == "local") {
			t.Fatalf("reapproved command on %s: %+v", cluster, actual)
		}
	}
	delete(invite, "preview")
	invite["userId"] = seedUser(t, store, "new-referee", assignedServersOnly, "new-referee-password")
	call(adminToken, adminCSRF, "POST", members+"/preview", invite, http.StatusForbidden, nil)
	library.TemplateGrants = nil
	call(adminToken, adminCSRF, "GET", "/access/roles", nil, 200, &library)
	if len(library.TemplateGrants) != 2 || library.TemplateGrants[1].TemplatePermission == nil ||
		library.TemplateGrants[1].TemplatePermission.Definition == pause.TemplatePermission.Definition {
		t.Fatal("expected the reapproved selector in the picker")
	}
	invite["grants"] = []sa.Grant{{Action: "server.view"}, library.TemplateGrants[1]}
	call(adminToken, adminCSRF, "POST", members+"/preview", invite, http.StatusOK, nil)
	withdraw := map[string]string{"operation": "withdraw"}
	call(adminToken, adminCSRF, "POST", "/access/templates/renamed-release/preview?cluster=away", withdraw, 200, &preview)
	withdraw["preview"] = preview.Preview
	call(adminToken, adminCSRF, "PUT", alias, withdraw, 204, nil)
	library.RoleTemplateGrants = nil
	call(adminToken, adminCSRF, "GET", "/access/roles", nil, 200, &library)
	if len(library.TemplateGrants) != 0 || len(library.RoleTemplateGrants) != 0 {
		t.Fatal("withdrawn definitions still appear as published permissions")
	}
	call(adminToken, adminCSRF, "POST", "/access/roles/new-lead/preview", roleChange, 400, nil)
	roleChange.Operation, roleChange.Name = "edit", "Renamed lead"
	writeRole() // Retain a dormant selection during an unrelated edit.
	roleChange.Grants = roleChange.Grants[1:]
	writeRole()
	roleChange.Grants = append(roleChange.Grants, pause)
	call(adminToken, adminCSRF, "POST", rolePath+"/preview", roleChange, 400, nil)
	for _, route := range []string{alias, path} {
		var state struct{ Policy access.Publication }
		call(adminToken, adminCSRF, "GET", route, nil, 200, &state)
		if len(state.Policy.Permissions) != 0 || state.Policy.LastDecision != "withdraw" {
			t.Fatalf("withdrawal did not reach %s: %+v", route, state.Policy)
		}
	}

	// An installed command has its own publication and renewal, neither
	// of which should grant or remove access on any server.
	var epoch int64
	for _, step := range []struct{ operation, invalid string }{
		{"publish-permission", "reapprove"},
		{"reapprove", "publish-permission"},
	} {
		wrong := map[string]string{"operation": step.invalid, "id": optional}
		call(adminToken, adminCSRF, "POST", path+"/preview", wrong, http.StatusBadRequest, nil)
		call(adminToken, adminCSRF, "PUT", path, wrong, http.StatusBadRequest, nil)
		request := map[string]string{"operation": step.operation, "id": optional}
		var proposed struct {
			After               access.Publication
			AffectedServerCount int
			Preview             string
		}
		call(adminToken, adminCSRF, "POST", path+"/preview", request, http.StatusOK, &proposed)
		grant := proposed.After.Permissions[optional]
		if proposed.Preview == "" || proposed.AffectedServerCount != 0 || len(proposed.After.Permissions) != 1 ||
			grant.Definition != before.Candidate.QuickActions[0].Definition || grant.Epoch <= epoch || len(grant.Grant.Selectors) != 1 ||
			grant.Grant.Selectors[0].ActionID != "resume-match" {
			t.Fatalf("unexpected quick action preview: %+v", proposed)
		}
		epoch = grant.Epoch
		request["preview"] = proposed.Preview
		call(adminToken, adminCSRF, "PUT", path, request, http.StatusNoContent, nil)
		var stored struct{ Policy access.Publication }
		call(adminToken, adminCSRF, "GET", alias, nil, http.StatusOK, &stored)
		if !reflect.DeepEqual(stored.Policy, proposed.After) {
			t.Fatalf("alias has %+v, reviewed %+v", stored.Policy, proposed.After)
		}
	}
}
