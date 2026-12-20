package rbac

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"reflect"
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
	op := string(action)
	if action == FileUpload {
		op = "stream"
	}
	for _, raw := range paths {
		if !p.AllowsFileRequest(op, url.Values{"path": {raw}}) {
			return false
		}
	}
	return true
}

func bindFileRequest(ctx context.Context, req *http.Request, b access.Binding, action FileAction) (context.Context, error) {
	rt := access.RuntimeFrom(ctx)
	if user := auth.UserFromContext(ctx); user == nil || user.ID != b.Snapshot.UserID || rt == nil {
		return ctx, ErrFileAccessDenied
	}
	caller, sftp := auth.SFTPCallerFromContext(ctx)
	if sftp && caller.SessionID <= 0 {
		return ctx, ErrFileAccessDenied
	}
	policy, ok := b.Snapshot.FilePolicy(ctx, b.Server, sftp)
	if !ok {
		return ctx, ErrFileAccessDenied
	}
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return ctx, ErrFileAccessDenied
	}
	target := b.Server.Target
	routeAction, server, ok := FileActionForRoute(req.Method, req.URL.Path)
	if !ok || routeAction != action || server != target.Name ||
		(sftp || q.Has("expectedUID")) && (len(q["expectedUID"]) != 1 || q.Get("expectedUID") != target.UID) {
		return ctx, ErrFileAccessDenied
	}
	op := path.Base(req.URL.Path)
	if op == "review" && (sftp || len(req.Header.Values("X-Gameplane-Server-UID")) != 1 ||
		req.Header.Get("X-Gameplane-Server-UID") != target.UID) {
		return ctx, ErrFileAccessDenied
	}
	if q.Has("intent") && !sftp {
		return ctx, ErrFileAccessDenied
	}
	if op == "archive" {
		op = "archiveDownload"
		if req.Method == http.MethodPost {
			op = "archiveCreate"
		}
	}
	wire := policy
	if strings.HasPrefix(op, "edit") {
		wire.EditOwner = auth.FileEditOwner(req, target.RegistrationUID, target.NamespaceUID)
	}
	if !wire.AllowsFileRequest(op, q) {
		return ctx, ErrFileAccessDenied
	}
	// The resolver pinned the workload client before reading the server.
	// An independent lookup by UID would accept a replacement client with
	// the same object IDs and duplicate work at every stream check.
	reload := b.ReadCurrent
	b.ReadCurrent = nil
	b.Revalidate = func(check context.Context, id int64) bool {
		if id != b.Snapshot.UserID || reload == nil {
			return false
		}
		current, valid := reload(check)
		if !valid {
			return false
		}
		active, allowed := current.Snapshot.FilePolicy(check, current.Server, sftp)
		return allowed && reflect.DeepEqual(policy, active) && check.Err() == nil
	}
	ctx = access.WithBinding(ctx, b)
	return context.WithValue(ctx, filePolicyKey{}, wire), nil
}
