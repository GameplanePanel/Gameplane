package rbac

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// FleetScope is the narrowest binding on which the key can be assigned.
// A primary panel assignment can retain workload permissions at their
// original reach. Scope alone does not establish authority or identity.
type FleetScope string

// The fleet scope constants identify the narrowest eligible binding.
const (
	FleetPanel     FleetScope = "panel"
	FleetCluster   FleetScope = "cluster"
	FleetNamespace FleetScope = "namespace"
)

// AllowsWorkloadBinding reports whether this key can appear on the proposed
// workload binding. Its registration and (for an exact binding) namespace
// UID must be verified separately, including for local workload bindings.
func (s FleetScope) AllowsWorkloadBinding(exactNamespace bool) bool {
	return s == FleetNamespace || s == FleetCluster && !exactNamespace
}

// WorkloadPermissionAllowed applies the same catalog scope to assignments,
// live role expansion and shared definition edits.
func WorkloadPermissionAllowed(key string, exactNamespace bool) bool {
	permission, ok := fleetRegistry[key]
	return ok && permission.Scope.AllowsWorkloadBinding(exactNamespace)
}

// FleetView names the object to resolve and its permitted read projections.
// Any one listed projection satisfies this view. Multiple FleetViews on an
// operation are conjunctive. All checks use the acting credential.
type FleetView struct {
	Target string   `json:"target"`
	AnyOf  []string `json:"anyOf"`
}

// FleetOperation describes one dispatch or projected response. On mixed
// requests the handler must authorize every changed operation and field.
// Broad keys name existing effects for preview. The caller must still match
// the concrete historical route, field, selector and credential before
// considering the broad key as an alternative grant.
type FleetOperation struct {
	ID       string      `json:"id"`
	Target   string      `json:"target"`
	Effect   string      `json:"effect"`
	Checks   string      `json:"checks,omitempty"`
	Mutation bool        `json:"mutation"`
	Views    []FleetView `json:"views,omitempty"`
}

// FleetSelection describes choices persisted with the key. Identity choices
// must also be resolved from the verified target inventory before assignment.
type FleetSelection struct {
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Fields   []string `json:"fields,omitempty"`
}

// Validate checks the shape of an explicit selection. A required identity
// selection cannot be left empty to acquire all present and future targets.
func (s FleetSelection) Validate(values []string) error {
	if s.Required && len(values) == 0 {
		return fmt.Errorf("an explicit %s selection is required", s.Kind)
	}
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		switch {
		case s.Kind == "":
			return fmt.Errorf("permission does not accept selectors")
		case v == "" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "*?\x00\r\n"):
			return fmt.Errorf("invalid %s selection", s.Kind)
		case len(s.Fields) > 0 && !slices.Contains(s.Fields, v):
			return fmt.Errorf("unrecognized %s field %q", s.Kind, v)
		case seen[v]:
			return fmt.Errorf("duplicate %s selection %q", s.Kind, v)
		}
		seen[v] = true
	}
	return nil
}

// FleetPermission is a versioned spec 039 catalog entry.
type FleetPermission struct {
	Key        string           `json:"key"`
	Scope      FleetScope       `json:"scope"`
	Baseline   bool             `json:"baseline"`
	Selection  FleetSelection   `json:"selection,omitzero"`
	Operations []FleetOperation `json:"operations"`
}

func (p FleetPermission) clone() FleetPermission {
	p.Selection.Fields = slices.Clone(p.Selection.Fields)
	p.Operations = slices.Clone(p.Operations)
	for i := range p.Operations {
		op := &p.Operations[i]
		op.Views = slices.Clone(op.Views)
		for j := range op.Views {
			op.Views[j].AnyOf = slices.Clone(op.Views[j].AnyOf)
		}
	}
	return p
}

// LookupFleetPermission looks up an exact spec 039 key. The protected admin
// wildcard and keys owned by other specs are outside this contract.
func LookupFleetPermission(key string) (FleetPermission, bool) {
	p, ok := fleetRegistry[key]
	return p.clone(), ok
}

// FleetCatalog returns the 125 keys in deterministic order for review and
// impact previews. Grant availability in the editor is governed by Catalog.
func FleetCatalog() []FleetPermission {
	result := make([]FleetPermission, 0, len(fleetRegistry))
	for _, p := range fleetRegistry {
		result = append(result, p.clone())
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key < result[j].Key })
	return result
}

func view(target string, keys ...string) FleetView {
	return FleetView{Target: target, AnyOf: keys}
}

func readEffect(id, target, projection, checks string, views ...FleetView) FleetOperation {
	return FleetOperation{ID: id, Target: target, Effect: projection, Checks: checks, Views: views}
}

func writeEffect(id, target, effect, checks string, views ...FleetView) FleetOperation {
	return FleetOperation{ID: id, Target: target, Effect: effect, Checks: checks, Mutation: true, Views: views}
}

type fleetDefinitions map[string]FleetPermission

func (m fleetDefinitions) add(scope FleetScope, op FleetOperation) {
	if _, found := m[op.ID]; found {
		panic("duplicate fleet permission " + op.ID)
	}
	m[op.ID] = FleetPermission{Key: op.ID, Scope: scope, Operations: []FleetOperation{op}}
}

func (m fleetDefinitions) selection(key string, s FleetSelection) {
	p := m[key]
	if p.Key == "" {
		panic("missing fleet permission " + key)
	}
	p.Selection = s
	m[key] = p
}

func (m fleetDefinitions) variant(key string, op FleetOperation) {
	p := m[key]
	if p.Key == "" {
		panic("missing fleet permission " + key)
	}
	p.Operations = append(p.Operations, op)
	m[key] = p
}

var fleetRegistry = func() fleetDefinitions {
	m := make(fleetDefinitions)
	m.panelOperations()
	m.workloadOperations()
	m.baselineOperations()
	return m
}()

func (m fleetDefinitions) panelOperations() {
	add := func(op FleetOperation) { m.add(FleetPanel, op) }
	target := view("account", "users:profile:read")
	lookup := view("exactAccountIdentifier", "users:lookup")
	role := view("panelRole", "roles:read")
	add(readEffect("users:lookup", "exactAccountIdentifier", "Account ID and display identity", "One exact identifier"))
	add(readEffect("users:list", "directory", "Directory identity rows", "Omit private profile fields"))
	add(readEffect("users:profile:read", "account", "Display name and ordinary contact fields", "Authorized account"))
	initialRole := "Explicit primary access selection. Assigning a role also checks users:assignRole and the selected role."
	add(writeEffect("users:invite", "exactAccountIdentifier", "Create a pending account", initialRole, lookup))
	add(writeEffect("users:create", "exactAccountIdentifier", "Create an account with an initial password", initialRole, lookup))
	add(writeEffect("users:edit", "account", "Edit ordinary profile fields", "Protect superior accounts and treat recovery fields as credential changes", target))
	add(writeEffect("users:disable", "account", "Suspend sign-in and invalidate issued access", "Protect superior accounts and the last usable primary admin", target))
	add(writeEffect("users:enable", "account", "Permit fresh sign-in", "Protect superior accounts and keep revoked credentials invalid", target))
	add(writeEffect("users:delete", "account", "Delete the account", "Protect superior accounts and the last usable primary admin", target))
	add(writeEffect("users:resetPassword", "account", "Reset a local password", "Check local sign-in, superior account and credential policy", target))
	add(writeEffect("users:assignRole", "account", "Set the primary panel role or return role control to SSO", "Check role ceiling, superior account and last usable primary admin", target, role))
	m.variant("users:assignRole", writeEffect("assignInitialRole", "exactAccountIdentifier", "Set the primary role at account creation", "Requires invite or create and the role ceiling", lookup, role))

	add(readEffect("userTokens:read", "accountToken", "MCP token metadata", "Omit stored token values"))
	add(writeEffect("userTokens:revoke", "accountToken", "Revoke one MCP token", "Check target-account protections", view("accountToken", "userTokens:read")))
	add(readEffect("userSftp:read", "accountCredential", "Key fingerprints and password status", "Omit key bodies, hashes and password values"))
	for _, action := range []string{"revokeKey", "revokePassword"} {
		add(writeEffect("userSftp:"+action, "accountCredential", "Revoke the selected SFTP credential and its sessions", "Check target-account protections and panel session", view("accountCredential", "userSftp:read")))
	}
	for _, action := range []string{"create", "edit", "delete"} {
		add(writeEffect("roles:"+action, "panelRole", action+" ordinary panel role", "Protect built-ins and enforce grants across all affected assignees", role))
	}
	for _, section := range []string{"general", "notifications", "telemetry", "i18n", "modRegistries", "auth"} {
		prefix := "config:" + section + ":"
		add(readEffect(prefix+"read", section, "Redacted "+section+" settings", "Restrict aggregate responses to visible sections"))
		if section != "auth" {
			add(writeEffect(prefix+"manage", section, "Change "+section+" settings", "Check install-time policy and changes to credential recipients independently", view(section, prefix+"read")))
		}
	}
	for _, section := range []string{"notifications", "modRegistries"} {
		prefix := "config:" + section + ":"
		for _, action := range []string{"replaceCredential", "removeCredential"} {
			add(writeEffect(prefix+action, section, action+" on the selected provider or sink", "Write-only secret. Validate endpoint and sharing policy.", view(section, prefix+"read")))
		}
	}
	add(writeEffect("config:notifications:test", "notifications", "Send a test to a configured sink", "Check the configured recipient", view("notifications", "config:notifications:read")))

	const registration = "registration"
	regView := view(registration, "cluster:registrations:read")
	add(readEffect("cluster:registrations:read", registration, "Identity, connection status and credential presence", "Match exact choices by registration generation"))
	m.selection("cluster:registrations:read", FleetSelection{Kind: registration})
	for _, item := range []struct{ key, effect, check string }{
		{"register", "Register a workload cluster", "Validate the initial endpoint and credential ownership"},
		{"remove", "Remove a registration", "Check identity and owned secrets"},
		{"configureGateway", "Configure or remove a gateway", "Check endpoint and retained credential recipient"},
		{"joinNode", "Issue a node join command", "Default cluster with cluster operations enabled"},
		{"issueKubeconfig", "Issue a short-lived read kubeconfig", "Default cluster with cluster operations enabled. Issued credentials have a cluster-side lifetime."},
		{"replaceKubeconfig", "Replace a registration credential", "Verify registration generation, allowed endpoint and ownership of managed secrets"},
	} {
		target := registration
		required := regView
		if item.key == "register" {
			target = "registrationCollection"
			required = view(target, "cluster:registrations:read")
		}
		key := "cluster:" + item.key
		add(writeEffect(key, target, item.effect, item.check, required))
		if target == registration {
			m.selection(key, FleetSelection{Kind: registration})
		}
	}
}
