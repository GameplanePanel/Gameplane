package access

import (
	"slices"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func volumeStatRequest(req Request) bool {
	return req.Action == "files.stat" && req.Operation.Transport == "HTTP" &&
		(req.Operation.Name == "GET /servers/{name}/files/statfs" || req.Operation.Name == "GET /servers/{name}/files/readlink")
}

// RenameIntent evaluates the proposed source, destination and replacement
// together. This preview grants no access to the filesystem. The agent uses
// the same policy with the actual entry types and rechecks all descendants.
func (s Snapshot) RenameIntent(p sa.FilePolicy, req Request, value any, gates Gates) Decision {
	move, _ := value.(map[string]any)
	kind, _ := move["kind"].(string)
	to, _ := move["to"].(string)
	overwrite, explicit := move["overwrite"].(bool)
	if req.Action != "files.rename" || p.UID == "" || p.UID != s.Target.UID || gates.Resolve == nil ||
		len(move) != 3 || !explicit || (kind != "file" && kind != "directory") || !sa.ValidFilePath(to) {
		return Decision{Request: req, Status: Unavailable}
	}
	resolve := gates.Resolve
	gates.Resolve = func(r Request, a sa.Action) ([]Request, bool) {
		if r != req {
			return resolve(r, a)
		}
		if r.Operation.Transport == "SFTP" {
			return []Request{{Action: "sftp.connect", Operation: sa.Operation{Transport: "SFTP", Name: "file operations"}}}, true
		}
		return nil, r.Operation == Projection(r.Action)
	}
	d := s.Decide(req, gates)
	if d.Status == Permitted && !p.AllowsRename(req.Selector.Path, to, kind, overwrite) {
		d.Status = Denied
	}
	return d
}

// FileIntent describes selector authority for a proposed file operation.
// The agent separately opens the real entry, checks its type, and validates
// every touched descendant and overwrite in the same filesystem operation.
func FileIntent(p sa.FilePolicy, req Request, kind string) Decision {
	d := Decision{Request: req, Status: Denied}
	action, ok := sa.Lookup(req.Action)
	name, valid := sa.CanonicalFilePath(req.Selector.Path)
	if !ok || !valid || !requestSelector(action, req.Selector, req.Selector.Template) ||
		req.Operation.Transport != "HTTP" || !slices.Contains(action.Operations, req.Operation) {
		d.Status = Unavailable
		return d
	}
	// A file kind does not identify an edit session, a second path, or
	// aliases elsewhere on the volume. Never reduce those operations to a
	// permission on the submitted path.
	if volumeStatRequest(req) {
		if p.AllowsVolume("stat") {
			d.Status = Permitted
		}
		return d
	}
	stream := req.Action == "files.upload" && req.Operation.Name == "PUT /servers/{name}/files/stream"
	if !stream && req.Operation != Projection(req.Action) {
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
