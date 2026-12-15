package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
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
		if panel || before.Selected || after.Selected || before.View || after.View {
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

// A view may complete an issuance duty contributed by another binding.
// Compare the keys themselves, even when no current registration matches.
func issuanceChanged(before, after *workloadRole) bool {
	if before == nil {
		before = &workloadRole{}
	}
	for _, key := range []string{
		"cluster:manage", "cluster:joinNode", "cluster:issueKubeconfig", "cluster:registrations:read",
		"sftp:tokens:issue", "sftp:tokens:read",
	} {
		if slices.Contains(before.Permissions, key) != slices.Contains(after.Permissions, key) ||
			!slices.Equal(dedupSorted(before.Selections[key]), dedupSorted(after.Selections[key])) {
			return true
		}
	}
	return false
}

func reviewedPanelRole(role *workloadRole) *workloadRole {
	if role == nil {
		return nil
	}
	reviewed := &workloadRole{Permissions: dedupSorted(role.Permissions), Selections: panelChoiceSet{}}
	for key, values := range role.Selections {
		reviewed.Selections[key] = dedupSorted(values)
	}
	return reviewed
}

// reviewIssuance runs after the actor, all shared placements and selected
// targets are authorized. The private proposal binds the exact holders and
// permission sets. A nil prior definition distinguishes creation from editing.
func reviewIssuance(ctx context.Context, tx *sql.Tx, id scope.WorkloadIdentity, actor int64, name string, before, after *workloadRole, preview bool, presented string) (issuanceImpact, error) {
	var impact issuanceImpact
	if !preview && presented == "" {
		if issuanceChanged(before, after) {
			return impact, errScopeChanged
		}
		return impact, nil
	}
	refs, err := panelRoleAssignments(ctx, tx, name)
	if err != nil {
		return impact, err
	}
	before, after = reviewedPanelRole(before), reviewedPanelRole(after)
	impact.Credentials = credentialEffects(id, before, after, true)
	seen := map[scope.WorkloadIdentity]bool{id: true}
	for _, ref := range refs {
		if ref.Kind == "workload" && !seen[ref.Scope] {
			impact.Credentials = append(impact.Credentials, credentialEffects(ref.Scope, before, after, false)...)
			seen[ref.Scope] = true
		}
	}
	base, err := policyDigest([]any{"panel-role-issuance", actor, name, before, after, refs, impact.Credentials})
	if err != nil {
		return impact, fmt.Errorf("digest panel issuance review: %w", err)
	}
	if !preview {
		_, err := consumeReview(ctx, tx, actor, base, presented, scopeReceipt{})
		return impact, err
	}
	// Repeating an expired review must not revive a former token.
	token, err := policyDigest([]string{base, rand.Text()})
	if err != nil {
		return impact, fmt.Errorf("generate panel issuance confirmation: %w", err)
	}
	impact.Preview, err = saveReview(ctx, tx, actor, base, token, scopeReceipt{})
	return impact, err
}

func (h *roleHandler) previewIssuance(w http.ResponseWriter, req *http.Request) {
	var body roleCreateReq
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if !identifierRE.MatchString(body.Name) || body.Operation != "create" && body.Operation != "edit" {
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
	var actorScopes, placements map[scope.WorkloadIdentity]bool
	if name != "" {
		actorScopes, placements, err = h.sharedRoleScopes(req, name)
		if err != nil {
			workloadError(w, req, err)
			return
		}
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
	if name == "" {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM roles WHERE name=?)", body.Name).Scan(&exists); err != nil {
			workloadError(w, req, fmt.Errorf("check proposed panel role name: %w", err))
			return
		}
		if exists {
			httperr.WriteMessage(w, req, messages.New("server.roles.role_already_exists", nil))
			return
		}
	} else {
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
	if name != "" {
		update := roleUpdateReq{Permissions: &body.Permissions, Selections: &choices}
		if err := sharedEditAllowed(req, tx, name, update, actorScopes, placements); err != nil {
			workloadError(w, req, err)
			return
		}
	}
	impact, err := reviewIssuance(ctx, tx, id, actor.ID, body.Name, before, &after, true, "")
	if err != nil {
		workloadError(w, req, err)
		return
	}
	writeJSON(w, impact)
}
