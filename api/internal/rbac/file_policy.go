package rbac

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type filePolicyKey struct{}

// BoundFilePolicy returns the policy pinned to this request's server identity.
func BoundFilePolicy(ctx context.Context) (sa.FilePolicy, bool) {
	p, ok := ctx.Value(filePolicyKey{}).(sa.FilePolicy)
	return p, ok
}

func visibleFileNames(p sa.FilePolicy, paths, names []string) []string {
	parent := "."
	if len(paths) == 1 {
		var ok bool
		parent, ok = sa.CanonicalFilePath(paths[0])
		if !ok {
			return nil
		}
	}
	var result []string
	for _, name := range names {
		if !sa.ValidFilePath(name) || name == "." || strings.Contains(name, "/") {
			continue
		}
		if p.Reachable("files.list", sa.FileChild(parent, name)) {
			result = append(result, name)
		}
	}
	return result
}

func filePathsAllowed(p sa.FilePolicy, action FileAction, paths []string) bool {
	if len(paths) == 0 {
		return p.Reachable("files."+string(action), ".")
	}
	if action == FileRename {
		if len(paths) != 2 {
			return false
		}
		from, validFrom := sa.CanonicalFilePath(paths[0])
		to, validTo := sa.CanonicalFilePath(paths[1])
		if !validFrom || !validTo || from == "." || to == "." || from == to ||
			!p.Allows("files.rename", from) || !p.Allows("files.rename", to) ||
			!p.Allows("files.delete", from) || !p.Allows("files.list", to) {
			return false
		}
		// The agent resolves the actual kind, descendants and any overwrite.
		return p.Allows("files.read", from) && p.Allows("files.create", to) ||
			p.Allows("files.list", from) && p.Allows("files.mkdir", to)
	}
	for _, raw := range paths {
		name, ok := sa.CanonicalFilePath(raw)
		if !ok || name == "." && action != FileList && action != FileStat && action != "multipart" {
			return false
		}
		switch action {
		case FileList:
			if !p.Reachable("files.list", name) {
				return false
			}
		case "multipart":
			if !p.AllowsChild(name, "files.upload", "files.create", "files.list") &&
				!p.AllowsChild(name, "files.upload", "files.write", "files.read") {
				return false
			}
		case FileUpload:
			if !p.CanProbe("write", name) {
				return false
			}
		case FileDelete:
			if !p.CanProbe("delete", name) {
				return false
			}
		case FileWrite:
			create := p.Allows("files.create", name) && p.Allows("files.list", name)
			replace := p.Allows("files.write", name) && p.Allows("files.read", name)
			if !create && !replace {
				return false
			}
		case FileCreate, FileMkdir:
			if !p.Allows("files."+string(action), name) || !p.Allows("files.list", name) {
				return false
			}
		case FileDownload, "archiveDownload", "archiveCreate":
			if !p.Allows("files."+string(action), name) || !p.Allows("files.read", name) ||
				action == "archiveDownload" && !p.Allows("files.download", name) {
				return false
			}
		default:
			if !p.Allows("files."+string(action), name) {
				return false
			}
		}
	}
	return true
}

func bindFileRequest(ctx context.Context, req *http.Request, b access.Binding, action FileAction) (context.Context, error) {
	rt := access.RuntimeFrom(ctx)
	if user := auth.UserFromContext(ctx); user == nil || user.ID != b.Snapshot.UserID || rt == nil {
		return ctx, ErrFileAccessDenied
	}
	_, sftp := auth.SFTPCallerFromContext(ctx)
	policy, ok := b.Snapshot.FilePolicy(ctx, b.Server, sftp)
	if !ok {
		return ctx, ErrFileAccessDenied
	}
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return ctx, ErrFileAccessDenied
	}
	paths := q["path"]
	if strings.HasSuffix(req.URL.Path, "/files/review") {
		if sftp || len(req.Header.Values("X-Gameplane-Server-UID")) != 1 || req.Header.Get("X-Gameplane-Server-UID") != b.Server.Target.UID || len(paths) != 1 {
			return ctx, ErrFileAccessDenied
		}
		name, valid := sa.CanonicalFilePath(paths[0])
		if !valid || name == "." || !policy.Allows("files.list", name) {
			return ctx, ErrFileAccessDenied
		}
	}
	if sftp && (len(q["expectedUID"]) != 1 || q.Get("expectedUID") != b.Server.Target.UID) {
		return ctx, ErrFileAccessDenied
	}
	if q.Has("intent") {
		if !sftp || action != FileStat || len(q["intent"]) != 1 || len(paths) != 1 {
			return ctx, ErrFileAccessDenied
		}
		p, ok := sa.CanonicalFilePath(paths[0])
		if !ok || p == "." || !policy.CanProbe(q.Get("intent"), p) {
			return ctx, ErrFileAccessDenied
		}
		// The agent returns only the values needed to open the authorized
		// operation and checks the actual filesystem object before doing so.
		action = ""
	}
	if action == FileUpload && req.Method == http.MethodPost {
		action = "multipart"
	}
	if strings.HasSuffix(req.URL.Path, "/archive") {
		if len(paths) == 0 {
			return ctx, ErrFileAccessDenied
		}
		action = "archiveDownload"
		if req.Method == http.MethodPost {
			action = "archiveCreate"
			if len(q["dest"]) != 1 || !filePathsAllowed(policy, FileCreate, q["dest"]) {
				return ctx, ErrFileAccessDenied
			}
		}
	} else if action != FileRename {
		if len(paths) == 0 {
			paths = []string{"."}
		}
		if len(paths) != 1 {
			return ctx, ErrFileAccessDenied
		}
	} else {
		paths = nil
	}
	if action != "" && !filePathsAllowed(policy, action, paths) {
		return ctx, ErrFileAccessDenied
	}
	if action == FileUpload && q.Has("offset") {
		offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
		if err != nil || offset < 0 || len(q["offset"]) != 1 {
			return ctx, ErrFileAccessDenied
		}
		if offset > 0 {
			// Resuming always copies bytes from an existing file.
			name, _ := sa.CanonicalFilePath(paths[0])
			if !policy.Allows("files.read", name) || !policy.Allows("files.write", name) {
				return ctx, ErrFileAccessDenied
			}
		}
	}
	target := b.Server.Target
	b.Revalidate = func(check context.Context, id int64) bool {
		if id != b.Snapshot.UserID {
			return false
		}
		live, err := rt.Resolve(check, target.Cluster, target.Namespace, target.Name)
		if err != nil || live.Target.UID != target.UID || live.Target.NamespaceUID != target.NamespaceUID || live.Target.RegistrationUID != target.RegistrationUID {
			return false
		}
		current, err := access.Load(check, rt.Store, id, live.Target)
		if err != nil {
			return false
		}
		active, allowed := current.FilePolicy(check, live, sftp)
		return allowed && reflect.DeepEqual(policy, active)
	}
	ctx = access.WithBinding(ctx, b)
	return context.WithValue(ctx, filePolicyKey{}, policy), nil
}
