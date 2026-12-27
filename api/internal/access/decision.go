// Package access resolves ordinary server permissions on one verified target.
// The same snapshot, selector checks and effect expansion drive both decisions
// and impact previews. A snapshot is valid for one request/stream revalidation.
package access

import (
	"slices"
	"strconv"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Target is resolved by the server from the live registration, namespace and
// GameServer. Template and TemplateRoles are verified against effective module
// semantics. Names locate stale Blocks for review, never positive assignments.
type Target struct {
	Cluster, RegistrationUID, Namespace, NamespaceUID, Name, UID, Template string
	OwnerID                                                                int64
	TemplateRoles                                                          map[string]bool
	// Definitions maps stable local permission IDs to the semantics verified
	// on this server's effective snapshot. A missing entry grants nothing.
	Definitions map[string]string
	// Departures records the last time each now-effective meaning was lost.
	Departures map[string]string
	// Unverified identifies individual definitions with an unreadable history page.
	Unverified map[string]bool
	// Trusted live prerequisites for direct delegation, never request data.
	effectivePermissions []sa.PermissionDefinition
}

func (t Target) verified() bool {
	return t.verifiedPlacement() && t.UID != ""
}

func (t Target) verifiedPlacement() bool {
	return t.Cluster != "" && t.RegistrationUID != "" && t.Namespace != "" && t.NamespaceUID != "" && t.Name != ""
}

// Request uses the catalog operation of the actual transport, including its
// canonical route pattern. Selector qualifiers come from the effective target.
type Request struct {
	Action    string       `json:"action"`
	Selector  sa.Selector  `json:"selector,omitzero"`
	Operation sa.Operation `json:"operation"`
}

// Gates come from the authenticated credential and the specific adapter.
// Resolve checks capability, redaction, confinement and protected conditions,
// and returns every additional same-UID action/selector the operation entails.
// Different-UID effects must be authorized against those targets in the same
// policy snapshot. Returning false leaves the action unavailable.
type Gates struct {
	Credential  func(Request) bool
	Resolve     func(Request, sa.Action) ([]Request, bool)
	filePreview func(Snapshot) (sa.FilePolicy, bool)
	server      *Server
}

// Source identifies a single reason for a grant or Block. Only authorized
// administrative projections may disclose these IDs or blocked target details.
type Source struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Role       string `json:"role,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Template   string `json:"template,omitempty"`
	Permission string `json:"permission,omitempty"`
	Definition string `json:"definition,omitempty"`
}

type assignment struct {
	source Source
	grants []sa.Grant
}
type block struct {
	id, role, action string
	selectors        []sa.Selector
	stale            bool
}
type fleetGrant struct {
	source     Source
	key        string
	namespaced bool
}

// Snapshot contains only grants that match this caller and target.
type Snapshot struct {
	Target          Target
	UserID          int64
	PrimaryAdmin    bool
	enabled         bool
	prospective     bool
	provision       bool
	allows          []assignment
	roles           map[string]bool
	unverifiedRoles map[string]bool
	fleet           []fleetGrant
	blocks          []block
	Mismatches      []Suspension
	approved        map[string]approved
}

func (s Snapshot) validTarget() bool {
	if s.provision {
		return s.Target.verifiedPlacement() && s.Target.UID == "" && s.Target.OwnerID == 0
	}
	return s.Target.verified()
}

// HasServerRole checks both direct and inherited assignments against the live target.
func (s Snapshot) HasServerRole(id string) bool {
	return s.enabled && s.roles[id]
}

// A missing template or origin proof disables role grants. It cannot
// establish that a role assigned to this UID or its scope no longer
// matches for a Block. A verified different template is conclusive.
func (s Snapshot) blockRole(id string) bool {
	return s.roles[id] || s.unverifiedRoles[id]
}

// The status vocabulary is identical for enforcement and preview.
const (
	Permitted   = "permitted"
	Denied      = "denied"
	Unavailable = "unavailable"
)

// Decision preserves independently supplying grants and the full prerequisite
// tree. A handler should expose only its caller-visible projection.
type Decision struct {
	Request Request `json:"request"`
	Status  string  `json:"status"`
	// ConsoleShortcut distinguishes live console I/O from a delegated
	// action. Only a fresh server-side decision may select this path.
	ConsoleShortcut bool       `json:"-"`
	Grants          []Source   `json:"grants,omitempty"`
	Blocks          []Source   `json:"blocks,omitempty"`
	Missing         []string   `json:"missing,omitempty"`
	Needed          []Decision `json:"needed,omitempty"`
	// Only the membership picker exposes a hint for a failed server-only preview.
	AvailabilityHint string `json:"availabilityHint,omitempty"`
	unavailableCheck string
}

// Decide evaluates one request. Unknown actions, missing guards and dependency
// cycles fail closed. No decision survives this immutable snapshot.
func (s Snapshot) Decide(req Request, gates Gates) Decision {
	return s.decide(req, gates, map[Request]bool{})
}

func (s Snapshot) decide(req Request, gates Gates, visiting map[Request]bool) Decision {
	d := Decision{Request: req, Status: Denied}
	if !s.enabled || s.UserID <= 0 && !s.prospective || !s.validTarget() || gates.Credential == nil || !gates.Credential(req) {
		return d
	}
	a, ok := sa.Lookup(req.Action)
	if !ok || visiting[req] || !slices.Contains(a.Operations, req.Operation) || !requestSelector(a, req.Selector, s.Target.Template) {
		d.Status = Unavailable
		return d
	}
	visiting[req] = true
	defer delete(visiting, req)
	if req.Action == "actions.run" {
		return s.commandDecision(req, a, gates, visiting)
	}
	return s.decideEffects(req, a, gates, visiting)
}

func (s Snapshot) decideEffects(req Request, a sa.Action, gates Gates, visiting map[Request]bool) Decision {
	d := Decision{Request: req, Status: Denied}
	d.Grants = s.sources(req)
	d.Blocks = s.blockSources(req)
	if a.ViewField != "" {
		// Dedicated credential and mapping duties change the same field as
		// a settings update. Its edit Block follows the effect, without
		// requiring or conferring a general settings edit grant.
		edit := Request{Action: "settings.networking.edit", Selector: sa.Selector{Field: a.ViewField}}
		d.Blocks = append(d.Blocks, s.blockSources(edit)...)
	}
	if len(d.Blocks) > 0 {
		return d
	}
	var needs []Request
	if a.Check != "" {
		if gates.Resolve == nil {
			d.Status = Unavailable
			return d
		}
		var ok bool
		needs, ok = gates.Resolve(req, a)
		if !ok && gates.server != nil && isModeration(req.Action) {
			ok = s.MappedModeration(*gates.server, req.Action) != ""
		}
		if !ok {
			d.Status = Unavailable
			d.unavailableCheck = a.Check
			return d
		}
	}
	for _, id := range a.Required {
		prereq := projections[id]
		dep := Request{Action: id, Operation: prereq.operation}
		if prereq.selected {
			dep.Selector = req.Selector
			if a.ViewField != "" {
				dep.Selector = sa.Selector{Field: a.ViewField}
			}
		}
		needs = append(needs, dep)
	}
	for _, need := range needs {
		decision := s.decide(need, gates, visiting)
		d.Needed = append(d.Needed, decision)
		if decision.Status != Permitted && !slices.Contains(d.Missing, need.Action) {
			d.Missing = append(d.Missing, need.Action)
		}
	}
	if len(d.Grants) > 0 && len(d.Missing) == 0 {
		d.Status = Permitted
	}
	return d
}

func requestSelector(a sa.Action, s sa.Selector, template string) bool {
	if s.Template != "" && s.Template != template {
		return false
	}
	if a.SelectorKind == sa.NoSelector {
		return s == (sa.Selector{})
	}
	// This checks syntax and qualification only; an unselected field cannot
	// authorize itself. A path request always denotes an individual entry.
	if a.SelectorKind == sa.PathSelector && s.Mode != "exact" {
		return false
	}
	grantSelector := s
	if a.SelectorKind == sa.PathSelector && s.Path == "." {
		grantSelector.Mode = "subtree"
	}
	return (sa.Grant{Action: a.ID, Selectors: []sa.Selector{grantSelector}}).Covers(s)
}

func (s Snapshot) sources(r Request) []Source {
	return s.sourcesFor(r, nil)
}

// A conditional handoff may use an independent fleet or owner source.
// For selected commands and metrics, a stored selector cannot substitute
// for the reviewed grant just because it quotes the permission digest.
func (s Snapshot) sourcesFor(r Request, selected *sa.PermissionReference) []Source {
	var out []Source
	if s.PrimaryAdmin {
		out = append(out, Source{Kind: "primary-admin", ID: "admin"})
	}
	individual := r.Action == "actions.run" && s.individualQuickAction(r.Selector)
	for _, a := range s.allows {
		for _, g := range a.grants {
			if selected != nil && (g.TemplatePermission == nil || *g.TemplatePermission != *selected) {
				continue
			}
			if individual && (g.TemplatePermission == nil || g.TemplatePermission.ID != sa.QuickActionID(r.Selector.ActionID)) {
				continue
			}
			if g.Action == r.Action && s.covers(g, r.Selector) {
				source := a.source
				if ref := g.TemplatePermission; ref != nil {
					source.Template, source.Permission, source.Definition = ref.Template, ref.ID, ref.Definition
				}
				if !slices.Contains(out, source) {
					out = append(out, source)
				}
			}
		}
	}
	key := baselineKey(r)
	// Publishing a new optional command must not expand a fleet writer's
	// historical rights. Only a selected grant supplies this named action.
	if individual {
		key = ""
	}
	for _, f := range s.fleet {
		if f.key == key && key != "" {
			out = append(out, f.source)
		}
		if f.key == "servers:inventory" && r.Action == "server.view" &&
			(r.Operation.Name == "GET /fleet/servers" || r.Operation.Name == "GET /servers" || r.Operation.Name == "GET /servers/{name}") {
			out = append(out, f.source)
		}
	}
	// Typed settings writes carry the same field/effect checks as the full
	// server PUT. Neither operation gains write authority from ownership.
	settingsWrite := r.Operation.Name == "PUT /servers/{name}" || strings.HasPrefix(r.Operation.Name, "PUT /servers/{name}/settings/")
	if s.Target.OwnerID == s.UserID && ((ownerKey(key) && !settingsWrite) || ownerMembership(r.Action)) {
		out = append(out, Source{Kind: "owner", ID: strconv.FormatInt(s.UserID, 10), Scope: s.Target.UID})
	}
	return out
}

func (s Snapshot) covers(g sa.Grant, want sa.Selector) bool {
	ref := g.TemplatePermission
	if ref == nil || len(g.Selectors) == 0 {
		return g.Covers(want)
	}
	if ref.Template != s.Target.Template || s.Target.Unverified[ref.ID] || ref.Definition != s.Target.Definitions[ref.ID] {
		return false
	}
	// The approval row and effective definition verified this particular
	// mapping. Different local IDs may map to the same canonical selector.
	for _, sel := range g.Selectors {
		mapped := want
		mapped.Template, mapped.Definition = sel.Template, sel.Definition
		if (sa.Grant{Action: g.Action, Selectors: []sa.Selector{sel}}).Covers(mapped) {
			return true
		}
	}
	return false
}

func ownerKey(key string) bool {
	return key == "servers:read" || key == "servers:write" || key == "servers:console"
}

func ownerMembership(id string) bool {
	switch id {
	case "members.view", "members.invite", "members.edit", "members.remove":
		return true
	}
	return false
}

func (s Snapshot) blockSources(r Request) []Source {
	var out []Source
	for _, b := range s.blocks {
		if b.action != r.Action || (b.role != "" && !s.blockRole(b.role)) {
			continue
		}
		if !blockMatches(b, r) {
			continue
		}
		kind := "block"
		if b.stale {
			kind = "stale-block"
		}
		out = append(out, Source{Kind: kind, ID: b.id, Role: b.role})
	}
	return out
}

func blockMatches(b block, r Request) bool {
	if len(b.selectors) == 0 {
		return true
	}
	for _, sel := range b.selectors {
		want := r.Selector
		if sel.Template != "" && (sel.Template == want.Template || b.stale) {
			// A new definition cannot lift a Block on the same template and
			// selection. A stale target retains the hold across templates too.
			want.Template, want.Definition = sel.Template, sel.Definition
		}
		if (sa.Grant{Action: b.action, Selectors: []sa.Selector{sel}}).Covers(want) {
			return true
		}
	}
	return false
}

// Change retains before/after sources even when the effective outcome survives.
type Change struct {
	Before Decision `json:"before"`
	After  Decision `json:"after"`
}

// Preview applies exactly the same decisions as dispatch.
func Preview(before, after Snapshot, requests []Request, g Gates) []Change {
	out := make([]Change, 0, len(requests))
	beforeGates, afterGates := filePreviewGates(before, g), filePreviewGates(after, g)
	for _, r := range requests {
		out = append(out, Change{Before: before.Decide(r, beforeGates), After: after.Decide(r, afterGates)})
	}
	return out
}
