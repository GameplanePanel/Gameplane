package serveraccess

import (
	"net/url"
	"strconv"
	"strings"
)

// MaxFileDepth limits the components in each path, including moved descendants.
const MaxFileDepth = 128

// AllowsRename checks the effects of a proposed move on one server. Both
// paths are canonical. The agent supplies the observed kind and whether it
// will replace an existing entry. It also inspects the entries themselves.
func (p FilePolicy) AllowsRename(from, to, kind string, replace bool) bool {
	if from == "." || to == "." || from == to || strings.HasPrefix(to, from+"/") || strings.HasPrefix(from, to+"/") ||
		strings.Count(from, "/") >= MaxFileDepth || strings.Count(to, "/") >= MaxFileDepth {
		return false
	}
	switch kind {
	case "file":
		return p.Allows("files.rename", from) && p.Allows("files.delete", from) && p.Allows("files.read", from) &&
			p.Allows("files.rename", to) && p.Allows("files.create", to) && p.Allows("files.list", to) &&
			(!replace || p.Allows("files.write", to) && p.Allows("files.read", to))
	case "directory":
		// The kernel moves the whole directory in one syscall. Cover children
		// that another process can add after the agent walks the tree.
		for _, id := range []string{"rename", "delete", "read", "list"} {
			if !p.AllowsTree("files."+id, from) {
				return false
			}
		}
		for _, id := range []string{"rename", "create", "mkdir", "list"} {
			if !p.AllowsTree("files."+id, to) {
				return false
			}
		}
		return !replace || p.Allows("files.delete", to)
	default:
		return false
	}
}

// AllowsVolume requires every listed action across the whole volume. Even a
// single descendant Block rules out operations that can affect arbitrary aliases.
func (p FilePolicy) AllowsVolume(actions ...string) bool {
	for _, action := range actions {
		if !p.AllowsTree("files."+action, ".") {
			return false
		}
	}
	return len(actions) != 0
}

// AllowsFileRequest is the common preflight for the panel and scoped agent.
// The agent also checks the actual entry type, descendants and creation or
// replacement through descriptors. The caller checks the HTTP route and
// identifies archiveCreate or archiveDownload from the HTTP method.
func (p FilePolicy) AllowsFileRequest(op string, q url.Values) bool {
	archive := op == "archiveCreate" || op == "archiveDownload"
	for key, values := range q {
		if len(values) != 1 && (!archive || key != "path") {
			return false
		}
	}
	if q.Has("intent") && op != "stat" || q.Has("target") && op != "link" && op != "symlink" {
		return false
	}
	if op == "rename" {
		// The body names both paths. The panel and the agent check them
		// after decoding the rename, before touching the filesystem.
		return p.Reachable("files.rename", ".")
	}
	if archive {
		return p.allowsArchive(q, op)
	}
	name, valid := CanonicalFilePath(q.Get("path"))
	if !valid {
		return false
	}
	switch op {
	case "list":
		return p.Reachable("files.list", name)
	case "stat":
		if q.Has("intent") {
			return name != "." && p.CanProbe(q.Get("intent"), name)
		}
		return p.Allows("files.stat", name)
	case "statfs", "readlink":
		return p.AllowsVolume("stat")
	case "upload":
		return p.AllowsChild(name, "files.upload", "files.create", "files.list") ||
			p.AllowsChild(name, "files.upload", "files.write", "files.read")
	case "chown", "setattr":
		// These modify the inode itself. A hard link may have other names
		// anywhere on the volume, including in another subtree.
		return p.AllowsVolume("write", "read")
	}
	if name == "." {
		return false
	}
	switch op {
	case "review":
		return p.Allows("files.list", name)
	case "read":
		return p.Allows("files.read", name)
	case "download":
		return p.CanProbe("read", name)
	case "delete", "mkdir":
		return p.CanProbe(op, name)
	case "create":
		return p.Allows("files.create", name) && p.Allows("files.list", name)
	case "write":
		return p.canWrite(name)
	case "stream":
		if q.Has("offset") {
			offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
			if err != nil || offset < 0 || offset > 0 && (!p.Allows("files.write", name) || !p.Allows("files.read", name)) {
				return false
			}
		}
		return p.CanProbe("write", name)
	case "link", "symlink":
		target := q.Get("target")
		if op == "link" {
			source, ok := CanonicalFilePath(target)
			if !ok || source == "." {
				return false
			}
		} else if !validLinkTarget(target) {
			return false
		}
		return p.AllowsVolume("create", "list", "read", "download")
	case "editopen", "editread", "editwrite", "editstat", "edittruncate", "editsync", "editcommit", "editabort":
		if p.EditOwner == "" || !p.CanProbe("write", name) {
			return false
		}
		if op == "editopen" {
			return p.canOpenEdit(name, q)
		}
		return q.Get("id") != "" && (op != "editread" || p.CanProbe("read", name))
	}
	return false
}

func (p FilePolicy) canOpenEdit(name string, q url.Values) bool {
	if q.Has("id") {
		return false
	}
	for _, key := range []string{"keep", "existing", "excl"} {
		if q.Has(key) && q.Get(key) != "true" && q.Get(key) != "false" {
			return false
		}
	}
	if q.Get("existing") == "true" {
		return q.Get("excl") != "true" && p.Allows("files.write", name) && p.Allows("files.read", name)
	}
	return q.Get("excl") != "true" || p.Allows("files.create", name) && p.Allows("files.list", name)
}

func (p FilePolicy) canWrite(name string) bool {
	return p.Allows("files.create", name) && p.Allows("files.list", name) ||
		p.Allows("files.write", name) && p.Allows("files.read", name)
}

func (p FilePolicy) allowsArchive(q url.Values, op string) bool {
	if op == "archiveCreate" {
		dest, ok := CanonicalFilePath(q.Get("dest"))
		if !ok || dest == "." || !p.Allows("files.create", dest) || !p.Allows("files.list", dest) {
			return false
		}
	}
	for _, raw := range q["path"] {
		name, ok := CanonicalFilePath(raw)
		if !ok || name == "." || !p.Allows("files."+op, name) || !p.Allows("files.read", name) ||
			op == "archiveDownload" && !p.Allows("files.download", name) {
			return false
		}
	}
	return len(q["path"]) > 0
}

// Only the agent can count the depth of the resolved parent and check
// whether a leading ".." would escape it.
func validLinkTarget(target string) bool {
	if target == "" || strings.HasPrefix(target, "/") {
		return false
	}
	for part := range strings.SplitSeq(target, "/") {
		if part != "" && part != ".." && !ValidFilePath(part) {
			return false
		}
	}
	return true
}
