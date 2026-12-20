package access

import (
	"context"
	"reflect"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// FilePolicy evaluates view, transport and credential prerequisites and projects
// the live policy for the agent. The agent checks the actual filesystem effects
// against these selectors after opening the path through confined descriptors.
func (s Snapshot) FilePolicy(ctx context.Context, srv Server, sftp bool) (sa.FilePolicy, bool) {
	policy := sa.FilePolicy{UID: s.Target.UID, Allow: map[string][]sa.Selector{}, Block: map[string][]sa.Selector{}}
	if !s.Target.verified() || !reflect.DeepEqual(srv.Target, s.Target) {
		return policy, false
	}
	gates := srv.Gates(ctx)
	if caller, ok := auth.SFTPCallerFromContext(ctx); ok && caller.SessionID == 0 {
		// Targeted login has verified a personal credential before calling here.
		// A service token by itself never selects a user's policy or reaches file I/O.
		if !sftp || caller.Cluster != s.Target.Cluster || caller.ServiceTokenID <= 0 {
			return policy, false
		}
		gates.Credential = func(req Request) bool {
			return req.Action == "server.view" || req.Action == "sftp.connect" || strings.HasPrefix(req.Action, "files.")
		}
	}
	if s.Decide(Request{Action: "server.view", Operation: Projection("server.view")}, gates).Status != Permitted {
		return policy, false
	}
	if sftp {
		gates.Resolve = func(_ Request, a sa.Action) ([]Request, bool) { return nil, a.ID == "sftp.connect" }
		if s.Decide(Request{Action: "sftp.connect", Operation: sa.Operation{Transport: "SFTP", Name: "file operations"}}, gates).Status != Permitted {
			return policy, false
		}
	}
	root := sa.Selector{Path: ".", Mode: "subtree"}
	for _, verb := range strings.Fields("list stat read download create write upload mkdir rename delete archiveDownload archiveCreate") {
		id := "files." + verb
		req := Request{Action: id, Operation: Projection(id), Selector: sa.Selector{Path: ".", Mode: "exact"}}
		if !gates.Credential(req) {
			continue
		}
		// The frozen HTTP file mapping and SFTP mapping both derive file reads
		// and writes from the same two legacy keys. The outer SFTP guard limits
		// the actual transport operations separately.
		key := baselineKey(req)
		if s.PrimaryAdmin || s.Target.OwnerID == s.UserID && ownerKey(key) || key != "" && s.HasFleet(key) {
			policy.Allow[id] = []sa.Selector{root}
		}
		for _, assignment := range s.allows {
			for _, grant := range assignment.grants {
				if grant.Action != id || sa.ValidateGrant(grant) != nil {
					continue
				}
				for _, sel := range grant.Selectors {
					if !verifiedFileSelector(srv, grant, sel) {
						continue
					}
					unqualified := sa.Selector{Path: sel.Path, Mode: sel.Mode}
					policy.Allow[id] = append(policy.Allow[id], unqualified)
				}
			}
		}
		for _, block := range s.blocks {
			if block.action != id || block.role != "" && !s.roles[block.role] {
				continue
			}
			if len(block.selectors) == 0 {
				policy.Block[id] = []sa.Selector{root}
				break
			}
			for _, sel := range block.selectors {
				// A stale or changed mapping retains a conservative path hold until reviewed.
				unqualified := sa.Selector{Path: sel.Path, Mode: sel.Mode}
				policy.Block[id] = append(policy.Block[id], unqualified)
			}
		}
		order := func(a, b sa.Selector) int {
			if cmp := strings.Compare(a.Path, b.Path); cmp != 0 {
				return cmp
			}
			return strings.Compare(a.Mode, b.Mode)
		}
		// Qualifications and independent assignments can collapse onto the
		// same path. Sort once before deduplication on each file request.
		for _, group := range []map[string][]sa.Selector{policy.Allow, policy.Block} {
			if len(group[id]) > 1 {
				slices.SortFunc(group[id], order)
				group[id] = slices.Compact(group[id])
			}
		}
	}
	return policy, !sftp || policy.Reachable("files.list", ".")
}

func verifiedFileSelector(srv Server, g sa.Grant, s sa.Selector) bool {
	if ref := g.TemplatePermission; ref != nil {
		return srv.Target.Template == ref.Template && !srv.Target.Unverified[ref.ID] && srv.Target.Definitions[ref.ID] == ref.Definition
	}
	if s.Template == "" {
		return true
	}
	current := srv.Request(g.Action, s, Projection(g.Action)).Selector
	return s.Template == current.Template && s.Definition == current.Definition
}

// filePreviewGates checks the same concrete selector projection exposed to the
// agent. Compound changes still require the live filesystem and both paths.
func filePreviewGates(snapshot Snapshot, gates Gates) Gates {
	if gates.filePreview == nil {
		return gates
	}
	policy, visible := gates.filePreview(snapshot)
	resolve := gates.Resolve
	gates.Resolve = func(req Request, a sa.Action) ([]Request, bool) {
		switch a.Check {
		case "endpoint-and-file-grants":
			return nil, visible && policy.Reachable("files.list", ".")
		case "confined-path":
			return nil, visible && (req.Action == "files.list" && policy.Reachable(req.Action, req.Selector.Path) || policy.Allows(req.Action, req.Selector.Path))
		}
		if resolve == nil {
			return nil, false
		}
		return resolve(req, a)
	}
	return gates
}
