package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestCredentialImpactOfLocalRoleChange(t *testing.T) {
	store := newTestStore(t)
	admin := seedUser(t, store, "credential-review", "admin", "")
	pgBind(t, store, admin, "admin")
	h, _ := bindingTestRouter(t, store, admin, bindingTestRegistry())
	const uid = "local-generation"
	const join = "cluster:joinNode"
	const cert = "cluster:issueKubeconfig"
	const view = "cluster:registrations:read"
	body := map[string]any{"operation": "create", "name": "credential-helper", "permissions": []string{join, view}, "selections": map[string][]string{join: {uid}, view: {uid}}}
	preview := func() issuanceImpact {
		t.Helper()
		r := rawBindingRequest(t, h, http.MethodPost, "/roles/permissions/issuance-preview", body)
		var impact issuanceImpact
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &impact) != nil || impact.Preview == "" || len(impact.Credentials) != 3 {
			t.Fatalf("impact: %d %s", r.Code, r.Body)
		}
		return impact
	}
	first := preview()
	node, kube := first.Credentials[0], first.Credentials[1]
	if node.Scope.RegistrationUID != uid || node.Duty != join || node.Before.Selected || !node.After.Selected || !node.After.View || node.LifetimeHours != 24 || kube.Duty != cert || kube.After.Selected || kube.LifetimeHours != 1 {
		t.Fatalf("initial impact: %+v", first)
	}
	body["issuancePreview"] = first.Preview
	r := rawBindingRequest(t, h, http.MethodPost, "/roles", body)
	if r.Code != 201 {
		t.Fatalf("confirm: %d %s", r.Code, r.Body)
	}
	body["operation"] = "edit"
	body["permissions"] = []string{cert}
	body["selections"] = map[string][]string{cert: {uid}}
	before := preview()
	if !before.Credentials[0].Before.Selected || before.Credentials[0].After.Selected || !before.Credentials[1].After.Selected || before.Credentials[1].After.View {
		t.Fatalf("removal and new grant missing its view: %+v", before)
	}
	body["issuancePreview"] = first.Preview
	r = rawBindingRequest(t, h, http.MethodPatch, "/roles/credential-helper", body)
	if r.Code != 409 {
		t.Fatalf("stale confirmation: %d %s", r.Code, r.Body)
	}
	body["issuancePreview"] = before.Preview
	r = rawBindingRequest(t, h, http.MethodPatch, "/roles/credential-helper", body)
	if r.Code != 200 {
		t.Fatalf("fresh confirmation: %d %s", r.Code, r.Body)
	}
}

func TestScopedServiceTokenImpact(t *testing.T) {
	role := &workloadRole{Permissions: []string{"sftp:tokens:issue", "sftp:tokens:read"}}
	id := scope.WorkloadIdentity{Cluster: "remote", Namespace: "*", RegistrationUID: "registered"}
	before := credentialEffects(id, role, nil, false)
	after := credentialEffects(id, nil, role, false)
	if len(before) != 1 || len(after) != 1 || before[0].Scope != id || before[0].Duty != "sftp:tokens:issue" || !before[0].Before.Selected || before[0].After.Selected || !after[0].After.View {
		t.Fatalf("issuance/revocation impacts: %+v %+v", before, after)
	}
	id.Namespace = "gameplane-games"
	if got := credentialEffects(id, nil, role, false); len(got) != 0 {
		t.Fatalf("namespace conferred cluster trust: %+v", got)
	}
}
