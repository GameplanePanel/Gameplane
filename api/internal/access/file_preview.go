package access

import (
	"slices"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// FileIntent describes selector authority for a proposed file operation.
// The agent separately opens the real entry, checks its type, and validates
// every touched descendant and overwrite in the same filesystem operation.
func FileIntent(p sa.FilePolicy, req Request, kind string) Decision {
	d := Decision{Request: req, Status: Denied}
	action, ok := sa.Lookup(req.Action)
	name, valid := sa.CanonicalFilePath(req.Selector.Path)
	if !ok || !valid || req.Selector.Mode != "exact" || !slices.Contains(action.Operations, req.Operation) || req.Operation.Transport != "HTTP" {
		d.Status = Unavailable
		return d
	}
	// The picker opens only when at least one immediate name satisfies all
	// authorities. A submitted filename receives its own exact-path decision.
	if kind == "browse-targets" {
		switch req.Action {
		case "files.mkdir", "files.create":
			if p.AllowsChild(name, req.Action, "files.list") {
				d.Status = Permitted
			}
		case "files.upload":
			if p.AllowsChild(name, req.Action, "files.create", "files.list") || p.AllowsChild(name, req.Action, "files.write", "files.read") {
				d.Status = Permitted
			}
		}
		return d
	}
	allows := func(check func(string, string) bool, actions ...string) bool {
		for _, verb := range actions {
			if !check("files."+verb, name) {
				return false
			}
		}
		return true
	}
	verb := strings.TrimPrefix(req.Action, "files.")
	permitted := false
	switch verb {
	case "list":
		permitted = kind == "directory" && p.Reachable(req.Action, name) || kind == "file" && p.Allows(req.Action, name)
	case "read":
		permitted = kind == "file" && p.Allows(req.Action, name)
	case "stat":
		permitted = (kind == "file" || kind == "directory") && p.Allows(req.Action, name)
	case "download", "write":
		permitted = kind == "file" && allows(p.Allows, verb, "read")
	case "create", "mkdir":
		permitted = kind == "new" && allows(p.Allows, verb, "list")
	case "upload":
		permitted = kind == "new" && allows(p.Allows, verb, "create", "list") || kind == "file" && allows(p.Allows, verb, "write", "read")
	case "delete", "archiveDownload", "archiveCreate":
		check := p.Allows
		if kind == "directory" {
			if !p.Allows(req.Action, name) || !p.Allows("files.list", name) {
				return d
			}
			// A narrower selector may cover every current child. The explicit
			// directory review checks those entries on the UID-bound agent.
			d.Status = Unavailable
			check = p.AllowsTree
			if !check("files.list", name) {
				return d
			}
		} else if kind != "file" {
			return d
		}
		permitted = allows(check, verb, "read") && (verb != "archiveDownload" || check("files.download", name))
	}
	if permitted {
		d.Status = Permitted
	}
	return d
}
