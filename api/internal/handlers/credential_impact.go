package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const (
	nodeJoinLifetime             = 24 * time.Hour
	requestedCertificateLifetime = time.Hour
)

type credentialGrant struct {
	Selected       bool     `json:"selected"`
	View           bool     `json:"view"`
	Selections     []string `json:"selections,omitempty"`
	ViewSelections []string `json:"viewSelections,omitempty"`
	Broad          bool     `json:"broad,omitempty"`
}
type credentialImpact struct {
	Duty          string                 `json:"duty"`
	ViewDuty      string                 `json:"viewDuty"`
	Scope         scope.WorkloadIdentity `json:"scope"`
	Before        credentialGrant        `json:"before"`
	After         credentialGrant        `json:"after"`
	LifetimeHours int                    `json:"lifetimeHours,omitempty"`
}

func contribution(role *workloadRole, uid, duty, view string) credentialGrant {
	if role == nil {
		return credentialGrant{}
	}
	broad := slices.Contains(role.Permissions, "cluster:manage")
	applies := func(key string) bool {
		if uid == "" && (rbac.RegistrationSelectionKey(key) || !broad) {
			return false
		}
		if broad {
			return true
		}
		if !slices.Contains(role.Permissions, key) {
			return false
		}
		return !rbac.RegistrationSelectionKey(key) || slices.Contains(role.Selections[key], uid) || slices.Contains(role.Selections[key], rbac.RegistrationCollection)
	}
	return credentialGrant{Selected: applies(duty), View: applies(view), Selections: role.Selections[duty], ViewSelections: role.Selections[view], Broad: broad}
}

func credentialEffects(id scope.WorkloadIdentity, prior, next *workloadRole, panel bool) []credentialImpact {
	var result []credentialImpact
	add := func(duty, view string, lifetime time.Duration) {
		before, after := contribution(prior, id.RegistrationUID, duty, view), contribution(next, id.RegistrationUID, duty, view)
		if panel || before.Selected || after.Selected {
			result = append(result, credentialImpact{duty, view, id, before, after, int(lifetime.Hours())})
		}
	}
	if panel {
		add("cluster:joinNode", "cluster:registrations:read", nodeJoinLifetime)
		add("cluster:issueKubeconfig", "cluster:registrations:read", requestedCertificateLifetime)
	}
	if id.Namespace == "*" {
		add("sftp:tokens:issue", "sftp:tokens:read", 0)
	}
	return result
}

type issuanceImpact struct {
	Credentials []credentialImpact `json:"credentials"`
	Preview     string             `json:"preview"`
}

func (h *roleHandler) issuanceScope(ctx context.Context, needed bool) (scope.WorkloadIdentity, error) {
	var empty scope.WorkloadIdentity
	if !needed {
		return empty, nil
	}
	resolver, ok := h.clusters.(scope.WorkloadResolver)
	if !ok {
		return empty, errScopeChanged
	}
	local := scope.DefaultCluster
	if registry, ok := h.clusters.(interface{ DefaultID() string }); ok {
		local = registry.DefaultID()
	}
	// An external management plane has no local workload on which to issue a join token or certificate.
	// Its historical cluster-management role can still issue SFTP tokens for registered remote workloads.
	if registry, ok := h.clusters.(*kube.Registry); ok && registry.Management().IsStandalone() {
		return scope.WorkloadIdentity{Cluster: local, Namespace: "*"}, nil
	}
	return resolver.ResolveWorkloadScope(ctx, local, "*")
}

func issuancePreview(id scope.WorkloadIdentity, actor int64, name string, before, after *workloadRole) (issuanceImpact, error) {
	impact := issuanceImpact{Credentials: credentialEffects(id, before, after, true)}
	signature, err := policyDigest(struct {
		Actor   int64
		Name    string
		Effects []credentialImpact
	}{actor, name, impact.Credentials})
	impact.Preview = signature
	return impact, err
}

func checkIssuancePreview(id scope.WorkloadIdentity, actor int64, name, signature string, before, after *workloadRole) error {
	if signature == "" {
		return nil
	}
	impact, err := issuancePreview(id, actor, name, before, after)
	if err != nil {
		return err
	}
	if impact.Preview != signature {
		return errScopeChanged
	}
	return nil
}

func (h *roleHandler) previewIssuance(w http.ResponseWriter, req *http.Request) {
	var body struct {
		roleCreateReq
		Operation string `json:"operation"`
	}
	if json.NewDecoder(req.Body).Decode(&body) != nil || !identifierRE.MatchString(body.Name) || body.Operation != "create" && body.Operation != "edit" {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	if _, ok := validatePermissions(body.Permissions); !ok {
		workloadError(w, req, errScopeEligibility)
		return
	}
	name := ""
	if body.Operation == "edit" {
		name = body.Name
	}
	ctx := req.Context()
	id, err := h.issuanceScope(ctx, true)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	live, err := h.selectionInputs(ctx, name, body.Selections)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, ok := roleWriter(w, req, tx, "roles:"+body.Operation, name, body.Permissions)
	if !ok {
		return
	}
	var before *workloadRole
	if name != "" {
		builtin, found, err := roleBuiltin(req, tx, name)
		if err != nil {
			workloadError(w, req, err)
			return
		}
		if !found {
			httperr.WriteMessage(w, req, messages.New("server.roles.role_not_found", nil))
			return
		}
		if builtin && (name == rbac.RoleAdmin || name == assignedServersOnly || !panelCan(actor, "roles:manage")) {
			accountDenied(w, req)
			return
		}
		stored, err := readWorkloadRole(ctx, tx, name)
		if err != nil {
			workloadError(w, req, err)
			return
		}
		before = &stored
	}
	choices, err := preparePanelSelections(ctx, tx, actor, name, body.Permissions, body.Selections, live)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	after := workloadRole{Permissions: body.Permissions, Selections: choices}
	impact, err := issuancePreview(id, actor.ID, body.Name, before, &after)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	writeJSON(w, impact)
}
