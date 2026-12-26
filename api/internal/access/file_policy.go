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
			if block.action != id || block.role != "" && !s.blockRole(block.role) {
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

func filePreviewGates(snapshot Snapshot, gates Gates) Gates {
	projected, _ := snapshot.FilePreviewGates(gates)
	return projected
}

// FilePreviewGates uses one concrete path policy for both access reviews and
// the caller's own preview. Keep the original credential checks on every
// decision, including any prerequisites specific to the requested transport.
func (s Snapshot) FilePreviewGates(gates Gates) (Gates, sa.FilePolicy) {
	if gates.filePreview == nil {
		return gates, sa.FilePolicy{}
	}
	policy, visible := gates.filePreview(s)
	resolve := gates.Resolve
	gates.Resolve = func(req Request, a sa.Action) ([]Request, bool) {
		switch a.Check {
		case "endpoint-and-file-grants":
			return nil, visible && policy.Reachable("files.list", ".")
		case "confined-path":
			path := req.Selector.Path
			allowed := visible && (req.Action == "files.list" && policy.Reachable(req.Action, path) || policy.Allows(req.Action, path))
			if volumeStatRequest(req) {
				return nil, visible && policy.AllowsVolume("stat")
			}
			if !allowed || req.Operation.Transport != "SFTP" {
				return nil, allowed && req.Operation == Projection(req.Action)
			}
			needs := []Request{{Action: "sftp.connect", Operation: sa.Operation{Transport: "SFTP", Name: "file operations"}}}
			switch req.Operation.Name {
			case "directory listing", "stat":
				return needs, true
			case "open for read":
				// An SSH read transfers bytes, even when previewing files.read.
				if req.Action == "files.read" {
					needs = append(needs, Request{Action: "files.download", Operation: Projection("files.download"), Selector: req.Selector})
				}
				return needs, true
			case "statvfs", "readlink":
				return needs, policy.AllowsVolume("stat")
			}
			// Compound edits still require the live filesystem, the edit
			// session or both paths. One readable entry cannot approve them.
			return nil, false
		}
		if resolve == nil {
			return nil, false
		}
		return resolve(req, a)
	}
	return gates, policy
}
